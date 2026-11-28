// Package logfile 实现 domain.LogReader：读取 pkg/logger 产出的 JSON 日志文件
//（~/.plumebot/logs/{debug,info,warn,error,fatal}.log + lumberjack 滚动备份），
// 供管理后端的日志浏览页按「等级 × 时间段 × trace_id」组合筛选（架构 §17.6）。
//
// 零第三方依赖（纯标准库）：日志目录经构造函数注入，本包不解析默认目录；
// 目录内的 gin.log（文本格式）与其它非级别文件天然不被匹配。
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
	// defaultLimit 是未指定 Limit 时的返回上限（service 侧另有归一，此处兜底直接调用本包的情形）。
	defaultLimit = 200
	// readChunkBytes 是尾部逆向分块读取的单次块大小（64KB）。
	readChunkBytes = 64 * 1024
	// maxLineBytes 是单行扫描上限（含 stacktrace 的长行预留 1MB）。
	maxLineBytes = 1024 * 1024
)

// levelFiles 是等级 → 文件前缀列表。error 与 fatal 各自独立读取对应日志文件。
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

// Reader 读取注入目录下的 JSON 日志文件（无状态，可并发使用）。
type Reader struct {
	dir string
}

// New 创建日志读取器；dir 为日志目录（调用方经 logger.Dir() 取实际生效目录后传入）。
func New(dir string) *Reader {
	return &Reader{dir: dir}
}

// Query 实现 domain.LogReader：按条件返回最新在前的一页日志。
// 策略（架构 §17.6）：按等级前缀分组，同等级内按 (活跃文件优先, mtime 降序, 文件名降序) 扫描
// → 文件内尾部逆向分块读取（追加写使文件内 ts 单调递增，遇到早于 Begin 的行即可停止读该文件）
// → 每个等级各自收集够 Offset+Limit+1 条即止（避免跨级别提前截断或高频级别遮蔽）
// → 跨等级合并后 **按 ts 稳定排序**再切页（消除跨级别写入交错与文件系统时间戳精度影响）。
func (r *Reader) Query(ctx context.Context, q entity.LogQuery) (entity.LogPage, error) {
	if err := ctx.Err(); err != nil {
		return entity.LogPage{}, err
	}

	limit := q.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	offset := max(q.Offset, 0)
	need := limit + offset + 1 // 多读一条用于判定 has_more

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
				return false // 损坏/非 JSON 行静默跳过
			}
			if q.Begin != nil && e.TS.Before(*q.Begin) {
				return true // 文件内 ts 递增：更早的行不必再看，换下一个文件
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
			continue // 读取失败（被清理/权限）跳过该文件，不阻塞浏览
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

// Fingerprint 实现 domain.LogReader：基于规范化查询条件与匹配日志文件元数据计算轻量摘要。
// 仅读取目录与文件 stat，不扫描文件内容。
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

// logFile 是候选日志文件及其元数据（用于确定性排序与指纹计算）。
type logFile struct {
	prefix string
	name   string
	path   string
	size   int64
	mod    time.Time
	active bool
}

// resolvePrefixes 将等级过滤条件归一为去重、升序的日志前缀列表。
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

// matchFiles 返回符合等级筛选的日志文件，先按等级前缀升序分组，同前缀内按 (活跃文件优先, mtime 降序, 文件名降序) 排序。
// 无 Levels 时读取全部级别；文件名匹配 "<level>.log"（当前）与 "<level>-<时间戳>.log"（滚动备份）。
func (r *Reader) matchFiles(levels []entity.LogLevel) ([]logFile, error) {
	prefixes := resolvePrefixes(levels)

	entries, err := os.ReadDir(r.dir)
	if err != nil {
		// 目录不存在（尚未产生日志）视为空结果，不报错阻塞浏览页。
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

// classifyLogFile 判断文件名是否属于目标等级日志，并返回所属前缀及是否为当前活跃文件（<level>.log）。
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

// hasLevelPrefix 判断文件名是否以某个等级前缀开头且其后是 ".log"（当前文件）
// 或 "-"（lumberjack 备份名，如 info-2026-09-21T00-00-00.000.log），
// 避免误匹配（gin.log 不以前缀开头，天然排除）。
func hasLevelPrefix(name string, prefixes []string) bool {
	_, matched, _ := classifyLogFile(name, prefixes)
	return matched
}

// scanFileReverse 从文件末尾按固定块逆向读取行并回调 fn；若 fn 返回 true 则立即停止扫描。
// 超过 maxLineBytes 的单行仅丢弃该行本身，不会导致整个文件被跳过。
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

// parseLine 解析一行 zap JSON 日志；非 JSON/缺 ts 的行返回 ok=false（静默跳过）。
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

// parseTS 解析 zap 的 ts 字段：NewProductionEncoderConfig 默认 EpochTimeEncoder → 浮点秒。
// 兼容字符串形式（自定义 encoder 场景），使日志格式演进时不致整页失效。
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

// toString 把 JSON 值转字符串（level/msg 正常情况下就是字符串）。
func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// matchTime 判断条目是否落在 [Begin, End] 内。
func matchTime(e entity.LogEntry, q entity.LogQuery) bool {
	if q.Begin != nil && e.TS.Before(*q.Begin) {
		return false
	}
	if q.End != nil && e.TS.After(*q.End) {
		return false
	}
	return true
}

// matchTrace 判断条目是否匹配 trace_id 过滤（空 = 不过滤）。
func matchTrace(e entity.LogEntry, q entity.LogQuery) bool {
	return q.TraceID == "" || e.TraceID == q.TraceID
}
