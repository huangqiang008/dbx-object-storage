package main

// prefix_test.go — 连接级对象前缀（issue #18）单测。
//
// 覆盖三件事：
//  1. 前缀规范化与 .. 越界拒绝；
//  2. parseConn 对三种入参形状（扁平驼峰 / 宿主蛇形 / 扁平蛇形）的解析；
//  3. prefixedDriver 对 key 的加/剥是否完整、是否漏掉 NextToken。

import (
	"io"
	"strings"
	"testing"
)

func TestNormalizeObjectPrefix(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"team/a", "team/a/"},
		{"team/a/", "team/a/"},
		{"/team/a/", "team/a/"},
		{"team\\a\\b", "team/a/b/"},
		{"a//b///", "a/b/"},
		{"folder", "folder/"},
	}
	for _, c := range cases {
		got, err := normalizeObjectPrefix(c.in)
		if err != nil {
			t.Errorf("normalizeObjectPrefix(%q) 报错: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("normalizeObjectPrefix(%q) = %q, 期望 %q", c.in, got, c.want)
		}
	}
}

func TestNormalizeObjectPrefixRejectsTraversal(t *testing.T) {
	for _, in := range []string{"team/../b", "../a", "a/./b/..", "a\\..\\b"} {
		if got, err := normalizeObjectPrefix(in); err == nil {
			t.Errorf("normalizeObjectPrefix(%q) = %q，期望拒绝 .. 路径段", in, got)
		}
	}
}

func TestParseConnObjectPrefix(t *testing.T) {
	cases := []struct {
		name  string
		param string
		want  string
	}{
		{
			"扁平驼峰（插件自带表单）",
			`{"endpoint":"e","accessKeyId":"a","accessKeySecret":"s","objectPrefix":"team/a"}`,
			"team/a/",
		},
		{
			"宿主 lifecycle 蛇形",
			`{"connection":{"name":"n","external_config":{"endpoint":"e","access_key_id":"a","bucket":"b","provider":"aliyun","object_prefix":"/team/a/"},"connection_secrets":{"access_key_secret":"s"}}}`,
			"team/a/",
		},
		{
			"扁平蛇形",
			`{"endpoint":"e","accessKeyId":"a","accessKeySecret":"s","object_prefix":"team\\a"}`,
			"team/a/",
		},
		{
			"未填写时保持为空",
			`{"endpoint":"e","accessKeyId":"a","accessKeySecret":"s","bucket":"b"}`,
			"",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, rerr := parseConn([]byte(c.param))
			if rerr != nil {
				t.Fatalf("parseConn 失败: %v", rerr)
			}
			if cfg.ObjectPrefix != c.want {
				t.Fatalf("ObjectPrefix = %q, 期望 %q", cfg.ObjectPrefix, c.want)
			}
		})
	}
}

func TestParseConnObjectPrefixRejectsTraversal(t *testing.T) {
	_, rerr := parseConn([]byte(`{"endpoint":"e","accessKeyId":"a","accessKeySecret":"s","objectPrefix":"team/../b"}`))
	if rerr == nil || !strings.Contains(rerr.Message, "..") {
		t.Fatalf("期望拒绝 .. 路径段，实际 rerr=%v", rerr)
	}
}

// ---------- 装饰器行为 ----------

// prefixFakeDriver 只实现被装饰器改写的几个方法，其余由嵌入的 nil 接口继承
// （测试不会调用到它们）。这样不用为一个前缀测试实现整套 StorageDriver。
type prefixFakeDriver struct {
	StorageDriver
	listReq   ListReq
	listPage  ListPage
	statPath  string
	putPath   string
	delPath   string
	moveFrom  string
	moveTo    string
	presign   string
	delPaths  []string
	delFails  []DeleteFailure
	delPrefix string
}

func (f *prefixFakeDriver) ListObjects(req ListReq) (ListPage, error) {
	f.listReq = req
	return f.listPage, nil
}

func (f *prefixFakeDriver) Stat(bucket, path string) (ObjMeta, error) {
	f.statPath = path
	return ObjMeta{}, nil
}

func (f *prefixFakeDriver) Put(bucket, path string, r io.Reader, size int64, mime string) error {
	f.putPath = path
	return nil
}

func (f *prefixFakeDriver) Delete(bucket, path string) error {
	f.delPath = path
	return nil
}

func (f *prefixFakeDriver) Move(bucket, from, to string) error {
	f.moveFrom, f.moveTo = from, to
	return nil
}

func (f *prefixFakeDriver) Presign(bucket, path string, expires int64) (string, error) {
	f.presign = path
	return "", nil
}

func (f *prefixFakeDriver) DeletePrefix(bucket, prefix string) (int, error) {
	f.delPrefix = prefix
	return 0, nil
}

func (f *prefixFakeDriver) DeleteMany(bucket string, paths []string) (int, []DeleteFailure) {
	f.delPaths = paths
	return 1, f.delFails
}

func TestPrefixedDriverListObjects(t *testing.T) {
	inner := &prefixFakeDriver{listPage: ListPage{
		Items: []ListItem{
			{Name: "team/a/sub/f.txt", Size: 3},
			{Name: "team/a/sub/dir/", IsDir: true},
		},
		NextToken: "team/a/sub/zzz.txt", // 不透明游标：必须原样返回给 UI
		Truncated: true,
	}}
	d := newPrefixedDriver(inner, "team/a/")
	page, err := d.ListObjects(ListReq{Prefix: "sub/", MaxKeys: 10})
	if err != nil {
		t.Fatalf("ListObjects 报错: %v", err)
	}
	if inner.listReq.Prefix != "team/a/sub/" {
		t.Errorf("下发的 Prefix = %q, 期望 team/a/sub/", inner.listReq.Prefix)
	}
	if len(page.Items) != 2 {
		t.Fatalf("Items 数量 = %d, 期望 2", len(page.Items))
	}
	if page.Items[0].Name != "sub/f.txt" || page.Items[1].Name != "sub/dir/" {
		t.Errorf("返回 Name 未剥离前缀: %+v", page.Items)
	}
	if page.NextToken != "team/a/sub/zzz.txt" {
		t.Errorf("NextToken 被误改: %q", page.NextToken)
	}
}

func TestPrefixedDriverListObjectsRoot(t *testing.T) {
	inner := &prefixFakeDriver{}
	d := newPrefixedDriver(inner, "team/a/")
	if _, err := d.ListObjects(ListReq{MaxKeys: 1}); err != nil {
		t.Fatalf("ListObjects 报错: %v", err)
	}
	// 这正是 issue #18：连接测试从「根」列举，实际必须落在授权前缀上。
	if inner.listReq.Prefix != "team/a/" {
		t.Fatalf("根列举 Prefix = %q, 期望 team/a/", inner.listReq.Prefix)
	}
}

func TestPrefixedDriverKeyPaths(t *testing.T) {
	inner := &prefixFakeDriver{}
	d := newPrefixedDriver(inner, "team/a/")

	if _, err := d.Stat("b", "x.txt"); err != nil {
		t.Fatal(err)
	}
	if inner.statPath != "team/a/x.txt" {
		t.Errorf("Stat path = %q", inner.statPath)
	}
	if err := d.Put("b", "x.txt", strings.NewReader("x"), 1, "text/plain"); err != nil {
		t.Fatal(err)
	}
	if inner.putPath != "team/a/x.txt" {
		t.Errorf("Put path = %q", inner.putPath)
	}
	if err := d.Delete("b", "x.txt"); err != nil {
		t.Fatal(err)
	}
	if inner.delPath != "team/a/x.txt" {
		t.Errorf("Delete path = %q", inner.delPath)
	}
	if err := d.Move("b", "a.txt", "b.txt"); err != nil {
		t.Fatal(err)
	}
	if inner.moveFrom != "team/a/a.txt" || inner.moveTo != "team/a/b.txt" {
		t.Errorf("Move = %q -> %q", inner.moveFrom, inner.moveTo)
	}
	if _, err := d.Presign("b", "x.txt", 60); err != nil {
		t.Fatal(err)
	}
	if inner.presign != "team/a/x.txt" {
		t.Errorf("Presign path = %q", inner.presign)
	}
	if _, err := d.DeletePrefix("b", "sub/"); err != nil {
		t.Fatal(err)
	}
	if inner.delPrefix != "team/a/sub/" {
		t.Errorf("DeletePrefix = %q", inner.delPrefix)
	}
}

func TestPrefixedDriverDeleteManyFailureKeys(t *testing.T) {
	inner := &prefixFakeDriver{delFails: []DeleteFailure{
		{Key: "team/a/x.txt", Error: "denied"},
	}}
	d := newPrefixedDriver(inner, "team/a/")
	_, fails := d.DeleteMany("b", []string{"x.txt", "y.txt"})
	if len(inner.delPaths) != 2 || inner.delPaths[0] != "team/a/x.txt" {
		t.Fatalf("下发 keys 未加前缀: %v", inner.delPaths)
	}
	if len(fails) != 1 || fails[0].Key != "x.txt" {
		t.Fatalf("失败清单未剥离前缀: %+v", fails)
	}
}

func TestNewPrefixedDriverEmptyPrefixIsIdentity(t *testing.T) {
	inner := &prefixFakeDriver{}
	if got := newPrefixedDriver(inner, ""); got != StorageDriver(inner) {
		t.Fatal("空前缀不应包装驱动")
	}
}

func TestNewDriverWrapsWhenPrefixSet(t *testing.T) {
	cfg := ConnConfig{
		Endpoint:        "https://oss-cn-hangzhou.aliyuncs.com",
		AccessKeyID:     "a",
		AccessKeySecret: "s",
		Bucket:          "b",
		ObjectPrefix:    "team/a/",
	}
	d, err := newDriver(cfg)
	if err != nil {
		t.Fatalf("newDriver 失败: %v", err)
	}
	if _, ok := d.(*prefixedDriver); !ok {
		t.Fatalf("期望 prefixedDriver，实际 %T", d)
	}
	cfg.ObjectPrefix = ""
	d, err = newDriver(cfg)
	if err != nil {
		t.Fatalf("newDriver 失败: %v", err)
	}
	if _, ok := d.(*aliyunDriver); !ok {
		t.Fatalf("空前缀时期望 aliyunDriver，实际 %T", d)
	}
}
