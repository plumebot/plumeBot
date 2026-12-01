// Package logfile 读取分级 JSON 日志文件并提供分页筛选与指纹能力。
package logfile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"plumebot/internal/domain/entity"
)

const (
	defaultLimit   = 200
	readChunkBytes = 64 * 1024   // 64 KiB
	maxLineBytes   = 1024 * 1024 // 1 MiB
)

var levelFiles = map[entity.LogLevel][]string{
	entity.LogLevelDebug: {"debug"},
	entity.LogLevelInfo:  {"info"},
	entity.LogLevelWarn:  {"warn"},
	entity.LogLevelError: {"error"},
	entity.LogLevelFatal: {"fatal"},
}

var allLevels = []entity.LogLevel{
	entity.LogLevelDebug,
	entity.LogLevelInfo,
	entity.LogLevelWarn,
	entity.LogLevelError,
	entity.LogLevelFatal,
}

// Reader 按等级和时间范围逆向读取日志目录中的 JSON 日志。
type Reader struct {
	dir string
}

func New(dir string) *Reader {
	return &Reader{dir: dir}
}

// Query 按等级、时间范围与 trace_id 返回最新在前的一页日志。
func (r *Reader) Query(ctx context.Context, q entity.LogQuery) (entity.LogPage, error) {
	if err := ctx.Err(); err != nil {
		return entity.LogPage{}, err
	}

	limit := q.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	offset := max(q.Offset, 0)
	need := limit + offset + 1

	files, err := r.matchFiles(q.Levels)
	if err != nil {
		return entity.LogPage{}, err
	}

	var matched []entity.LogEntry
	curPrefix := ""
	levelCount := 0
	stopLevel := false
	for _, f := range files {
		if f.prefix != curPrefix {
			curPrefix = f.prefix
			levelCount = 0
			stopLevel = false
		}
		if stopLevel {
			continue
		}
		if err := ctx.Err(); err != nil {
			return entity.LogPage{}, err
		}
		err := scanFileReverse(ctx, f.path, func(line string) bool {
			e, ok := parseLine(line)
			if !ok {
				return false
			}
			// 文件内时间戳单调递增，早于 Begin 时停止扫描当前文件。
			if q.Begin != nil && e.TS.Before(*q.Begin) {
				return true
			}
			if !matchTime(e, q) || !matchTrace(e, q) {
				return false
			}
			matched = append(matched, e)
			levelCount++
			if levelCount >= need {
				stopLevel = true
				return true
			}
			return false
		})
		if err != nil {
			if ctx.Err() != nil {
				return entity.LogPage{}, err
			}
			continue
		}
	}

	sort.SliceStable(matched, func(i, j int) bool { return matched[i].TS.After(matched[j].TS) })
	hasMore := len(matched) > offset+limit
	end := min(offset+limit, len(matched))
	items := matched[min(offset, end):end]
	if items == nil {
		items = []entity.LogEntry{}
	}
	return entity.LogPage{Items: items, HasMore: hasMore}, nil
}

// Fingerprint 基于查询条件与匹配日志文件元数据计算轻量摘要。
func (r *Reader) Fingerprint(ctx context.Context, q entity.LogQuery) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	files, err := r.matchFiles(q.Levels)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	limit := q.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	offset := max(q.Offset, 0)

	levels := make([]string, 0, len(q.Levels))
	seen := make(map[entity.LogLevel]struct{}, len(q.Levels))
	for _, lv := range q.Levels {
		if _, ok := seen[lv]; ok {
			continue
		}
		seen[lv] = struct{}{}
		levels = append(levels, string(lv))
	}
	sort.Strings(levels)

	h := sha256.New()
	writeUint32(h, uint32(len(levels)))
	for _, lv := range levels {
		writeLenString(h, lv)
	}
	writeLenString(h, q.TraceID)
	writeTimePtr(h, q.Begin)
	writeTimePtr(h, q.End)
	writeInt64(h, int64(limit))
	writeInt64(h, int64(offset))

	writeUint32(h, uint32(len(files)))
	for _, f := range files {
		writeLenString(h, f.name)
		writeInt64(h, f.size)
		writeInt64(h, f.mod.UnixNano())
	}

	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:16]), nil
}

func writeUint32(h io.Writer, v uint32) {
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], v)
	_, _ = h.Write(buf[:])
}

func writeInt64(h io.Writer, v int64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(v))
	_, _ = h.Write(buf[:])
}

func writeLenString(h io.Writer, s string) {
	writeUint32(h, uint32(len(s)))
	_, _ = io.WriteString(h, s)
}

func writeTimePtr(h io.Writer, t *time.Time) {
	if t == nil {
		_, _ = h.Write([]byte{0})
		return
	}
	_, _ = h.Write([]byte{1})
	writeInt64(h, t.UnixNano())
}

type logFile struct {
	prefix string
	name   string
	path   string
	size   int64
	mod    time.Time
	active bool
}

func resolvePrefixes(levels []entity.LogLevel) []string {
	target := levels
	if len(target) == 0 {
		target = allLevels
	}
	seen := make(map[string]struct{}, len(target))
	prefixes := make([]string, 0, len(target))
	for _, lv := range target {
		for _, p := range levelFiles[lv] {
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			prefixes = append(prefixes, p)
		}
	}
	sort.Strings(prefixes)
	return prefixes
}

func (r *Reader) matchFiles(levels []entity.LogLevel) ([]logFile, error) {
	prefixes := resolvePrefixes(levels)

	entries, err := os.ReadDir(r.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var files []logFile
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		prefix, matched, active := classifyLogFile(de.Name(), prefixes)
		if !matched {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		files = append(files, logFile{
			prefix: prefix,
			name:   de.Name(),
			path:   filepath.Join(r.dir, de.Name()),
			size:   info.Size(),
			mod:    info.ModTime(),
			active: active,
		})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].prefix != files[j].prefix {
			return files[i].prefix < files[j].prefix
		}
		if files[i].active != files[j].active {
			return files[i].active
		}
		if !files[i].mod.Equal(files[j].mod) {
			return files[i].mod.After(files[j].mod)
		}
		return files[i].name > files[j].name
	})
	return files, nil
}

func classifyLogFile(name string, prefixes []string) (prefix string, matched, active bool) {
	if !strings.HasSuffix(name, ".log") {
		return "", false, false
	}
	for _, p := range prefixes {
		if !strings.HasPrefix(name, p) {
			continue
		}
		rest := name[len(p):]
		if rest == ".log" {
			return p, true, true
		}
		if strings.HasPrefix(rest, "-") {
			return p, true, false
		}
	}
	return "", false, false
}

func hasLevelPrefix(name string, prefixes []string) bool {
	_, matched, _ := classifyLogFile(name, prefixes)
	return matched
}

// scanFileReverse 从文件末尾分块逆向读行，单行超限时仅丢弃该行。
func scanFileReverse(ctx context.Context, path string, fn func(line string) (stop bool)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return err
	}
	pos := st.Size()
	if pos <= 0 {
		return nil
	}

	buf := make([]byte, min(int64(readChunkBytes), pos))
	var carryParts [][]byte
	var carryLen int
	var dropCarry bool

	for pos > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(int64(readChunkBytes), pos)
		pos -= n
		chunk := buf[:n]
		if err := readFullAt(f, chunk, pos); err != nil {
			return err
		}

		end := len(chunk)
		for {
			idx := bytes.LastIndexByte(chunk[:end], '\n')
			if idx < 0 {
				rem := chunk[:end]
				if !dropCarry && len(rem) > 0 {
					if len(rem)+carryLen > maxLineBytes {
						dropCarry = true
						carryParts = nil
						carryLen = 0
					} else {
						cp := make([]byte, len(rem))
						copy(cp, rem)
						carryParts = append(carryParts, cp)
						carryLen += len(cp)
					}
				}
				break
			}

			seg := chunk[idx+1 : end]
			if dropCarry {
				dropCarry = false
				carryParts = nil
				carryLen = 0
			} else if len(seg)+carryLen <= maxLineBytes {
				var line string
				if carryLen == 0 {
					if len(seg) > 0 {
						line = string(seg)
					}
				} else {
					line = joinCarry(seg, carryParts, carryLen)
					carryParts = nil
					carryLen = 0
				}
				if line != "" && fn(line) {
					return nil
				}
			} else {
				carryParts = nil
				carryLen = 0
			}
			end = idx
		}
	}

	if !dropCarry && carryLen > 0 {
		fn(joinCarry(nil, carryParts, carryLen))
	}
	return nil
}

func joinCarry(seg []byte, parts [][]byte, totalLen int) string {
	buf := make([]byte, len(seg)+totalLen)
	off := copy(buf, seg)
	for i := len(parts) - 1; i >= 0; i-- {
		off += copy(buf[off:], parts[i])
	}
	return string(buf)
}

func readFullAt(r io.ReaderAt, buf []byte, off int64) error {
	read := 0
	for read < len(buf) {
		k, err := r.ReadAt(buf[read:], off+int64(read))
		read += k
		if err != nil && err != io.EOF {
			return err
		}
		if k == 0 {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}

func parseLine(line string) (entity.LogEntry, bool) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] != '{' {
		return entity.LogEntry{}, false
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return entity.LogEntry{}, false
	}
	ts, ok := parseTS(raw["ts"])
	if !ok {
		return entity.LogEntry{}, false
	}
	e := entity.LogEntry{
		TS:      ts,
		Level:   toString(raw["level"]),
		Message: toString(raw["msg"]),
	}
	if tid, ok := raw["trace_id"].(string); ok {
		e.TraceID = tid
	}
	delete(raw, "ts")
	delete(raw, "level")
	delete(raw, "msg")
	delete(raw, "trace_id")
	if len(raw) > 0 {
		e.Fields = raw
	}
	return e, true
}

func parseTS(v any) (time.Time, bool) {
	switch t := v.(type) {
	case float64:
		sec := int64(t)
		nsec := int64((t - float64(sec)) * 1e9)
		return time.Unix(sec, nsec), true
	case string:
		if parsed, err := time.Parse(time.RFC3339Nano, t); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func matchTime(e entity.LogEntry, q entity.LogQuery) bool {
	if q.Begin != nil && e.TS.Before(*q.Begin) {
		return false
	}
	if q.End != nil && e.TS.After(*q.End) {
		return false
	}
	return true
}

func matchTrace(e entity.LogEntry, q entity.LogQuery) bool {
	return q.TraceID == "" || e.TraceID == q.TraceID
}
