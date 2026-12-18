package main

// MCP 单文件传输。只传路径和结果，文件内容不经过 JSON-RPC。

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type mcpFileParams struct {
	Bucket    string `json:"bucket"`
	Path      string `json:"path"`
	LocalPath string `json:"localPath"`
	Mime      string `json:"mime"`
	Overwrite bool   `json:"overwrite"`
}

func (p *mcpFileParams) parse(params json.RawMessage) (StorageDriver, *RPCError) {
	if err := json.Unmarshal(params, p); err != nil {
		return nil, &RPCError{Code: -32602, Message: "文件传输参数无效: " + err.Error()}
	}
	if strings.TrimSpace(p.Path) == "" || strings.HasSuffix(p.Path, "/") || strings.Contains(p.Path, "\\") {
		return nil, &RPCError{Code: -32602, Message: "path 必须是包含文件名的对象 key"}
	}
	for _, part := range strings.Split(p.Path, "/") {
		if part == "." || part == ".." {
			return nil, &RPCError{Code: -32602, Message: "对象路径不能包含 . 或 .. 路径段"}
		}
	}
	bucket, rerr := currentBucket(p.Bucket)
	if rerr != nil {
		return nil, rerr
	}
	p.Bucket = bucket
	return getDriver()
}

func (p mcpFileParams) result(size int64) map[string]interface{} {
	return map[string]interface{}{
		"bucket": p.Bucket, "path": p.Path, "local_path": filepath.ToSlash(p.LocalPath), "size": size,
	}
}

// MCP 不接受原生选择器的 picked 豁免。逐级检查允许根目录以下的父目录，
// 避免尚未创建的子目录导致整条路径 EvalSymlinks 失败而漏掉中途的链接。
func checkMCPLocalPath(name string, mkdir bool) error {
	if !filepath.IsAbs(name) || strings.HasSuffix(filepath.ToSlash(name), "/") || strings.ContainsRune(name, 0) {
		return fmt.Errorf("local_path 必须是包含文件名的本地绝对路径")
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == "." || part == ".." {
			return fmt.Errorf("local_path 不能包含 . 或 .. 路径段")
		}
	}
	for _, root := range allowedRoots() {
		rel, err := filepath.Rel(root, name)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			continue
		}
		dir := root
		parts := strings.Split(rel, string(filepath.Separator))
		for _, part := range parts[:len(parts)-1] {
			dir = filepath.Join(dir, part)
			fi, err := os.Lstat(dir)
			if os.IsNotExist(err) && mkdir {
				if err := os.Mkdir(dir, 0o700); err != nil {
					return fmt.Errorf("创建下载目录失败: %w", err)
				}
				continue
			}
			if err != nil {
				return fmt.Errorf("检查本地目录失败: %w", err)
			}
			if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("本地路径包含链接或非目录: %s", dir)
			}
		}
		return nil
	}
	return fmt.Errorf("local_path 必须位于用户主目录或系统临时目录内")
}

func mcpUploadFile(params json.RawMessage) (interface{}, *RPCError) {
	if rerr := requireWritable(); rerr != nil {
		return nil, rerr
	}
	var p mcpFileParams
	d, rerr := p.parse(params)
	if rerr != nil {
		return nil, rerr
	}
	if err := checkMCPLocalPath(p.LocalPath, false); err != nil {
		return nil, &RPCError{Code: -32602, Message: err.Error()}
	}
	fi, err := os.Lstat(p.LocalPath)
	if err != nil {
		return nil, &RPCError{Code: -32000, Message: "检查上传文件失败: " + err.Error()}
	}
	if !fi.Mode().IsRegular() {
		return nil, &RPCError{Code: -32602, Message: "只允许上传本地普通文件"}
	}
	f, err := os.Open(p.LocalPath)
	if err != nil {
		return nil, &RPCError{Code: -32000, Message: "打开上传文件失败: " + err.Error()}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(fi, st) {
		return nil, &RPCError{Code: -32000, Message: "无法确认本地文件，请检查路径后重试"}
	}

	// 与 upload/begin 一样是写入前检查。MCP 不能在权限或网络错误时猜测对象不存在。
	if !p.Overwrite {
		if _, err := d.Stat(p.Bucket, p.Path); err == nil {
			return nil, &RPCError{Code: -32000, Message: "目标对象已存在，请更换 path 或确认后设置 overwrite=true"}
		} else if !isAliyunObjectMissing(err) && !isS3ObjectMissing(err) {
			return nil, &RPCError{Code: -32000, Message: "检查目标对象失败: " + err.Error()}
		}
	}
	if p.Mime == "" {
		p.Mime = guessMime(p.LocalPath)
	}
	// 直接传已校验的文件句柄，避免 SDK 再次按路径打开另一个文件。
	if err := d.Put(p.Bucket, p.Path, f, st.Size(), p.Mime); err != nil {
		return nil, &RPCError{Code: -32000, Message: "上传文件失败: " + err.Error()}
	}
	return p.result(st.Size()), nil
}

func mcpDownloadFile(params json.RawMessage) (interface{}, *RPCError) {
	var p mcpFileParams
	d, rerr := p.parse(params)
	if rerr != nil {
		return nil, rerr
	}
	if p.LocalPath == "" {
		dir, rerr := resolveDownloadDir("", false)
		if rerr != nil {
			return nil, rerr
		}
		p.LocalPath = filepath.Join(dir, sanitizeFilename(filepath.Base(p.Path)))
	}
	if err := checkMCPLocalPath(p.LocalPath, true); err != nil {
		return nil, &RPCError{Code: -32602, Message: err.Error()}
	}
	if _, err := os.Lstat(p.LocalPath); err == nil {
		return nil, &RPCError{Code: -32000, Message: "本地目标已存在，请更换 local_path"}
	} else if !os.IsNotExist(err) {
		return nil, &RPCError{Code: -32000, Message: "检查下载目标失败: " + err.Error()}
	}
	rd, err := d.OpenStream(p.Bucket, p.Path)
	if err != nil {
		return nil, &RPCError{Code: -32000, Message: "读取对象失败: " + err.Error()}
	}
	defer rd.Close()

	// 不复用 UI 的固定断点文件。随机临时文件写完再创建目标硬链接，
	// 即使下载期间出现同名文件也不会像 Rename 那样覆盖它。
	out, err := os.CreateTemp(filepath.Dir(p.LocalPath), ".dbx-download-*.part")
	if err != nil {
		return nil, &RPCError{Code: -32000, Message: "创建下载临时文件失败: " + err.Error()}
	}
	defer os.Remove(out.Name())
	n, err := io.Copy(out, rd)
	closeErr := out.Close()
	if err != nil {
		return nil, &RPCError{Code: -32000, Message: "下载文件失败: " + err.Error()}
	}
	if closeErr != nil {
		return nil, &RPCError{Code: -32000, Message: "写入本地文件失败: " + closeErr.Error()}
	}
	if err := os.Link(out.Name(), p.LocalPath); err != nil {
		return nil, &RPCError{Code: -32000, Message: "保存下载文件失败: " + err.Error()}
	}
	return p.result(n), nil
}
