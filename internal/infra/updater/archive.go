package updater

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"plumebot/internal/domain/entity"
)

// VerifyAndExtract 强制比对压缩包 SHA256 后安全解压目标可执行文件至 <exePath>.new。
// 无论成功或失败均会删除临时压缩包 archivePath。
func (u *Updater) VerifyAndExtract(archivePath, archiveName, expectedSHA256 string) (string, error) {
	defer func() {
		_ = os.Remove(archivePath)
	}()

	expected := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if expected == "" {
		return "", fmt.Errorf("%w: 缺少期望 SHA256 摘要", entity.ErrChecksumMismatch)
	}

	actual, err := fileSHA256(archivePath)
	if err != nil {
		return "", fmt.Errorf("计算压缩包 SHA256 失败: %w", err)
	}
	if !strings.EqualFold(actual, expected) {
		return "", fmt.Errorf("%w: 期望 %s，实际 %s", entity.ErrChecksumMismatch, expected, actual)
	}

	stagedPath := u.exePath + ".new"
	lowerName := strings.ToLower(archiveName)
	switch {
	case strings.HasSuffix(lowerName, ".zip"):
		if err := extractZipBinary(archivePath, stagedPath, u.maxBinaryBytes); err != nil {
			_ = os.Remove(stagedPath)
			return "", err
		}
	case strings.HasSuffix(lowerName, ".tar.gz"):
		if err := extractTarGzBinary(archivePath, stagedPath, u.maxBinaryBytes); err != nil {
			_ = os.Remove(stagedPath)
			return "", err
		}
	default:
		return "", fmt.Errorf("不支持的归档格式: %s", archiveName)
	}

	if err := os.Chmod(stagedPath, 0o755); err != nil {
		_ = os.Remove(stagedPath)
		return "", fmt.Errorf("设置新二进制权限失败: %w", err)
	}
	return stagedPath, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func extractZipBinary(archivePath, dstPath string, maxBytes int64) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("打开 zip 压缩包失败: %w", err)
	}
	defer zr.Close()

	var target *zip.File
	for _, f := range zr.File {
		if !isSafeArchiveEntry(f.Name) {
			return fmt.Errorf("检测到不安全的压缩包路径条目: %q", f.Name)
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("拒绝包含符号链接的压缩包条目: %q", f.Name)
		}
		if isTargetBinaryEntry(f.Name, true) {
			target = f
			break
		}
	}
	if target == nil {
		return fmt.Errorf("zip 压缩包内未找到目标可执行文件")
	}

	rc, err := target.Open()
	if err != nil {
		return fmt.Errorf("读取 zip 条目失败: %w", err)
	}
	defer rc.Close()

	return writeBoundedFile(dstPath, rc, maxBytes)
}

func extractTarGzBinary(archivePath, dstPath string, maxBytes int64) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("打开 tar.gz 压缩包失败: %w", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("解压 gzip 流失败: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 tar 条目失败: %w", err)
		}
		if !isSafeArchiveEntry(hdr.Name) {
			return fmt.Errorf("检测到不安全的压缩包路径条目: %q", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return fmt.Errorf("拒绝包含链接的压缩包条目: %q", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if isTargetBinaryEntry(hdr.Name, false) {
			return writeBoundedFile(dstPath, tr, maxBytes)
		}
	}
	return fmt.Errorf("tar.gz 压缩包内未找到目标可执行文件")
}

func writeBoundedFile(dstPath string, r io.Reader, maxBytes int64) error {
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("写入暂存二进制 %s 失败: %w", dstPath, err)
	}
	n, copyErr := io.Copy(out, io.LimitReader(r, maxBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("解压二进制内容失败: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭暂存二进制失败: %w", closeErr)
	}
	if n > maxBytes {
		return fmt.Errorf("解压二进制体积超过限制（>%d 字节）", maxBytes)
	}
	if n == 0 {
		return fmt.Errorf("解压得到的二进制为空文件")
	}
	return nil
}

func isSafeArchiveEntry(raw string) bool {
	if raw == "" || strings.ContainsRune(raw, 0) || strings.Contains(raw, "\\") || strings.Contains(raw, ":") {
		return false
	}
	if strings.HasPrefix(raw, "/") {
		return false
	}
	cleaned := path.Clean(raw)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return false
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func isTargetBinaryEntry(name string, isWindows bool) bool {
	base := path.Base(path.Clean(name))
	if isWindows {
		return strings.EqualFold(base, "plumebot.exe")
	}
	return base == "plumebot"
}
