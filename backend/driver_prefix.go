package main

// driver_prefix.go — 连接级「对象前缀」装饰器（issue #18）。
//
// 背景：RAM 子账号常被授予 bucket 内某个子目录的权限，例如
// acs:oss:*:*:my-bucket/team/a/*。此时从 bucket 根列举会返回
// "The bucket you access does not belong to you."（403），
// 因为 oss:ListObjects 的权限只覆盖该前缀。
//
// 做法：在连接配置里记一个 ObjectPrefix（规范化后以 "/" 结尾），
// 由 newDriver 把真实驱动包一层。装饰器对所有 key 类参数统一加前缀，
// 对 ListObjects 返回的 ListItem.Name 与 DeleteFailure.Key 统一剥离前缀，
// 让上层 RPC / UI 看到的仍然是「bucket 内的相对 key」，无需改动几十个 handler。
//
// 两个不能动的东西：
//   - ListPage.NextToken：服务端不透明游标（可能是完整 key），UI 原样透传；
//   - ListBuckets：桶列表与对象前缀无关。
//
// 装饰器只在 ObjectPrefix 非空时启用；留空时 newDriver 原样返回底层驱动，
// 旧连接行为完全不变。

import (
	"fmt"
	"io"
	"strings"
)

// normalizeObjectPrefix 规范化用户填写的对象前缀。
// 接受 "team/a"、"team/a/"、"/team/a/" 乃至 Windows 反斜杠写法；
// 统一输出 "team/a/"。拒绝 ".." 路径段，避免越出授权范围（既防误操作也防越权探测）。
func normalizeObjectPrefix(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.Trim(p, "/")
	if p == "" {
		return "", nil
	}
	segs := strings.FieldsFunc(p, func(r rune) bool { return r == '/' })
	for _, seg := range segs {
		if seg == ".." {
			return "", fmt.Errorf("对象前缀不能包含 .. 路径段")
		}
	}
	return strings.Join(segs, "/") + "/", nil
}

// prefixedDriver 通过嵌入接口转发未覆盖的方法，只重写需要改写 key 的那些。
type prefixedDriver struct {
	StorageDriver
	prefix string
}

// newPrefixedDriver 前缀为空时不包装，保持零开销与旧行为。
func newPrefixedDriver(inner StorageDriver, prefix string) StorageDriver {
	if prefix == "" {
		return inner
	}
	return &prefixedDriver{StorageDriver: inner, prefix: prefix}
}

// key 把上层传来的相对 key 变成服务端 key。空路径（列举 bucket 根）即前缀本身。
func (d *prefixedDriver) key(path string) string {
	return d.prefix + strings.TrimPrefix(path, "/")
}

// unkey 把服务端返回的 key 还原为相对 key，供 UI 展示与后续操作。
func (d *prefixedDriver) unkey(name string) string {
	return strings.TrimPrefix(name, d.prefix)
}

// ---------- 列举 ----------

func (d *prefixedDriver) ListObjects(req ListReq) (ListPage, error) {
	req.Prefix = d.key(req.Prefix)
	page, err := d.StorageDriver.ListObjects(req)
	if err != nil {
		return page, err
	}
	for i := range page.Items {
		page.Items[i].Name = d.unkey(page.Items[i].Name)
	}
	// NextToken 是不透明游标（阿里云 NextMarker / S3 最后一条 key），
	// 由 UI 原样透传，驱动内部用完整 key 续页，这里不能剥离。
	return page, nil
}

// ---------- 读 ----------

func (d *prefixedDriver) Stat(bucket, path string) (ObjMeta, error) {
	return d.StorageDriver.Stat(bucket, d.key(path))
}

func (d *prefixedDriver) OpenRange(bucket, path string, offset, limit int64) (ObjMeta, io.ReadCloser, error) {
	return d.StorageDriver.OpenRange(bucket, d.key(path), offset, limit)
}

func (d *prefixedDriver) OpenStream(bucket, path string) (io.ReadCloser, error) {
	return d.StorageDriver.OpenStream(bucket, d.key(path))
}

func (d *prefixedDriver) Presign(bucket, path string, expires int64) (string, error) {
	return d.StorageDriver.Presign(bucket, d.key(path), expires)
}

func (d *prefixedDriver) GetObjectAcl(bucket, path string) (bool, error) {
	return d.StorageDriver.GetObjectAcl(bucket, d.key(path))
}

func (d *prefixedDriver) GetTags(bucket, path string) (map[string]string, error) {
	return d.StorageDriver.GetTags(bucket, d.key(path))
}

// ---------- 写 ----------

func (d *prefixedDriver) Put(bucket, path string, r io.Reader, size int64, mime string) error {
	return d.StorageDriver.Put(bucket, d.key(path), r, size, mime)
}

func (d *prefixedDriver) PutFromFile(bucket, path, filePath, mime string) error {
	return d.StorageDriver.PutFromFile(bucket, d.key(path), filePath, mime)
}

func (d *prefixedDriver) PutWithClass(bucket, path string, r io.Reader, size int64, mime, storageClass string) error {
	return d.StorageDriver.PutWithClass(bucket, d.key(path), r, size, mime, storageClass)
}

func (d *prefixedDriver) PutFromFileWithClass(bucket, path, filePath, mime, storageClass string) error {
	return d.StorageDriver.PutFromFileWithClass(bucket, d.key(path), filePath, mime, storageClass)
}

func (d *prefixedDriver) SetObjectAcl(bucket, path string, public bool) error {
	return d.StorageDriver.SetObjectAcl(bucket, d.key(path), public)
}

func (d *prefixedDriver) SetMeta(bucket, path string, patch MetaPatch) error {
	return d.StorageDriver.SetMeta(bucket, d.key(path), patch)
}

func (d *prefixedDriver) SetTags(bucket, path string, tags map[string]string) error {
	return d.StorageDriver.SetTags(bucket, d.key(path), tags)
}

// ---------- 删除 / 移动 / 复制 ----------

func (d *prefixedDriver) Delete(bucket, path string) error {
	return d.StorageDriver.Delete(bucket, d.key(path))
}

func (d *prefixedDriver) DeleteMany(bucket string, paths []string) (int, []DeleteFailure) {
	keys := make([]string, len(paths))
	for i, p := range paths {
		keys[i] = d.key(p)
	}
	n, fails := d.StorageDriver.DeleteMany(bucket, keys)
	for i := range fails {
		fails[i].Key = d.unkey(fails[i].Key)
	}
	return n, fails
}

func (d *prefixedDriver) DeletePrefix(bucket, prefix string) (int, error) {
	return d.StorageDriver.DeletePrefix(bucket, d.key(prefix))
}

func (d *prefixedDriver) Move(bucket, from, to string) error {
	return d.StorageDriver.Move(bucket, d.key(from), d.key(to))
}

func (d *prefixedDriver) Copy(bucket, from, to string) error {
	return d.StorageDriver.Copy(bucket, d.key(from), d.key(to))
}

func (d *prefixedDriver) MovePrefix(bucket, fromPrefix, toPrefix string) (int, error) {
	return d.StorageDriver.MovePrefix(bucket, d.key(fromPrefix), d.key(toPrefix))
}

// 跨桶操作：源桶与目标桶都套用同一连接前缀。
// 若两个桶的授权前缀不同，需要分别建连接——单连接只描述一个前缀。
func (d *prefixedDriver) CopyAcross(srcBucket, dstBucket, from, to string) error {
	return d.StorageDriver.CopyAcross(srcBucket, dstBucket, d.key(from), d.key(to))
}

func (d *prefixedDriver) MoveAcross(srcBucket, dstBucket, from, to string) error {
	return d.StorageDriver.MoveAcross(srcBucket, dstBucket, d.key(from), d.key(to))
}

func (d *prefixedDriver) CopyPrefixAcross(srcBucket, dstBucket, fromPrefix, toPrefix string) (int, error) {
	return d.StorageDriver.CopyPrefixAcross(srcBucket, dstBucket, d.key(fromPrefix), d.key(toPrefix))
}
