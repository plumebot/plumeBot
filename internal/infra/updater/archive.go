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
	"path/filepath"
	"strings"

	"plumebot/internal/domain/entity"
)

// VerifyAndExtract 强制比对压缩包 SHA256 后安全解压目标可执行文件至 <exePath>.new 与前端目录至同分区暂存目录。
// 无论成功或失败均会删除临时压缩包 archivePath。
func (u *Updater) VerifyAndExtract(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error) {
	defer func() {
		_ = os.Remove(archivePath)
	}()

	expected := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if expected == "" {
		return entity.StagedUpdate{}, fmt.Errorf("%w: 缺少期望 SHA256 摘要", entity.ErrChecksumMismatch)
	}

	actual, err := fileSHA256(archivePath)
	if err != nil {
		return entity.StagedUpdate{}, fmt.Errorf("计算压缩包 SHA256 失败: %w", err)
	}
	if !strings.EqualFold(actual, expected) {
		return entity.StagedUpdate{}, fmt.Errorf("%w: 期望 %s，实际 %s", entity.ErrChecksumMismatch, expected, actual)
	}

	staged := entity.StagedUpdate{
		BinaryPath: u.exePath + ".new",
		WebDirPath: u.stagedWebDirPath(),
	}
	cleanupStagedUpdate(staged)
	if err := os.MkdirAll(staged.WebDirPath, 0o755); err != nil {
		return entity.StagedUpdate{}, fmt.Errorf("创建暂存前端目录失败: %w", err)
	}

	lowerName := strings.ToLower(archiveName)
	switch {
	case strings.HasSuffix(lowerName, ".zip"):
		err = u.extractZipUpdate(archivePath, staged)
	case strings.HasSuffix(lowerName, ".tar.gz"):
		err = u.extractTarGzUpdate(archivePath, staged)
	default:
		err = fmt.Errorf("不支持的归档格式: %s", archiveName)
	}
	if err != nil {
		cleanupStagedUpdate(staged)
		return entity.StagedUpdate{}, err
	}

	if err := validateStagedWebDir(staged.WebDirPath); err != nil {
		cleanupStagedUpdate(staged)
		return entity.StagedUpdate{}, err
	}
	if err := os.Chmod(staged.BinaryPath, 0o755); err != nil {
		cleanupStagedUpdate(staged)
		return entity.StagedUpdate{}, fmt.Errorf("设置新二进制权限失败: %w", err)
	}
	return staged, nil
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

func (u *Updater) extractZipUpdate(archivePath string, staged entity.StagedUpdate) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("打开 zip 压缩包失败: %w", err)
	}
	defer zr.Close()

	var (
		foundBin      bool
		webFilesCount int
		webTotalBytes int64
	)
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
		cleaned := path.Clean(f.Name)
		switch {
		case isTargetBinaryEntry(cleaned, true):
			if foundBin {
				return fmt.Errorf("zip 压缩包包含重复的目标可执行文件: %q", f.Name)
			}
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("读取 zip 二进制条目失败: %w", err)
			}
			err = writeBoundedBinaryFile(staged.BinaryPath, rc, u.maxBinaryBytes)
			_ = rc.Close()
			if err != nil {
				return err
			}
			foundBin = true
		case isWebArchiveEntry(cleaned):
			rel := strings.TrimPrefix(cleaned, "web/")
			webFilesCount++
			if webFilesCount > u.maxWebFiles {
				return fmt.Errorf("前端静态文件数量超过限制（>%d）", u.maxWebFiles)
			}
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("读取 zip 前端文件 %q 失败: %w", f.Name, err)
			}
			written, writeErr := writeBoundedWebFile(filepath.Join(staged.WebDirPath, filepath.FromSlash(rel)), rc, u.maxWebTotalBytes-webTotalBytes)
			_ = rc.Close()
			if writeErr != nil {
				return writeErr
			}
			webTotalBytes += written
		}
	}
	if !foundBin {
		return fmt.Errorf("zip 压缩包内未找到目标可执行文件")
	}
	return nil
}

func (u *Updater) extractTarGzUpdate(archivePath string, staged entity.StagedUpdate) error {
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
	var (
		foundBin      bool
		webFilesCount int
		webTotalBytes int64
	)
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
		cleaned := path.Clean(hdr.Name)
		switch {
		case isTargetBinaryEntry(cleaned, false):
			if foundBin {
				return fmt.Errorf("tar.gz 压缩包包含重复的目标可执行文件: %q", hdr.Name)
			}
			if err := writeBoundedBinaryFile(staged.BinaryPath, tr, u.maxBinaryBytes); err != nil {
				return err
			}
			foundBin = true
		case isWebArchiveEntry(cleaned):
			rel := strings.TrimPrefix(cleaned, "web/")
			webFilesCount++
			if webFilesCount > u.maxWebFiles {
				return fmt.Errorf("前端静态文件数量超过限制（>%d）", u.maxWebFiles)
			}
			written, err := writeBoundedWebFile(filepath.Join(staged.WebDirPath, filepath.FromSlash(rel)), tr, u.maxWebTotalBytes-webTotalBytes)
			if err != nil {
				return err
			}
			webTotalBytes += written
		}
	}
	if !foundBin {
		return fmt.Errorf("tar.gz 压缩包内未找到目标可执行文件")
	}
	return nil
}

func writeBoundedBinaryFile(dstPath string, r io.Reader, maxBytes int64) error {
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

func writeBoundedWebFile(dstPath string, r io.Reader, remainingBudget int64) (int64, error) {
	if remainingBudget < 0 {
		return 0, fmt.Errorf("前端静态资源总大小超过限制")
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return 0, fmt.Errorf("创建暂存前端子目录失败: %w", err)
	}
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, fmt.Errorf("写入暂存前端文件 %s 失败: %w", dstPath, err)
	}
	n, copyErr := io.Copy(out, io.LimitReader(r, remainingBudget+1))
	closeErr := out.Close()
	if copyErr != nil {
		return 0, fmt.Errorf("解压前端文件失败: %w", copyErr)
	}
	if closeErr != nil {
		return 0, fmt.Errorf("关闭暂存前端文件失败: %w", closeErr)
	}
	if n > remainingBudget {
		return 0, fmt.Errorf("前端静态资源总大小超过限制")
	}
	return n, nil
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

func isTargetBinaryEntry(cleaned string, isWindows bool) bool {
	if path.Dir(cleaned) != "." {
		return false
	}
	base := path.Base(cleaned)
	if isWindows {
		return strings.EqualFold(base, "plumebot.exe")
	}
	return base == "plumebot"
}

func isWebArchiveEntry(cleaned string) bool {
	return strings.HasPrefix(cleaned, "web/") && len(cleaned) > len("web/")
}
