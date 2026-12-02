package main

// rpc_mcp_test.go — MCP 工具桥的回归测试。
//
// 覆盖四个最容易出错的契约点：
//  1. mcp/tools 的工具清单：参数名正则、schema 子集、readOnlyHint 与写class的对应；
//  2. 会话路由：宿主把 connectionId 注入 arguments，dispatch 顶层解析不到，
//     handler 必须覆盖 currentConn，否则多连接会串到 default 会话；
//  3. lifecycle 建会话：外部 MCP 不会先走 UI 的 connection/connect，
//     必须能从 lifecycle payload 直接建 driver；
//  4. 结果形状：工具失败返回 isError:true 的 CallToolResult，不是 JSON-RPC error。

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestMCPTools_SchemaAndAnnotations(t *testing.T) {
	var nameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	argNameRe := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	seen := map[string]bool{}
	for _, tool := range mcpToolList {
		if !nameRe.MatchString(tool.Name) {
			t.Errorf("工具名 %q 不符合宿主参数名正则", tool.Name)
		}
		if seen[tool.Name] {
			t.Errorf("工具名重复: %s", tool.Name)
		}
		seen[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("%s: description 不能为空（模型靠它选工具）", tool.Name)
		}
		if tool.InputSchema.Type != "object" {
			t.Errorf("%s: inputSchema.type 必须是 object", tool.Name)
		}
		for key, raw := range tool.InputSchema.Properties {
			if !argNameRe.MatchString(key) {
				t.Errorf("%s: 参数名 %q 不合规", tool.Name, key)
			}
			prop, ok := raw.(map[string]interface{})
			if !ok || prop["type"] == nil || prop["description"] == nil {
				t.Errorf("%s.%s: 每个属性都要有 type 与 description", tool.Name, key)
			}
			// 宿主只接受可移植 schema 子集：不用 $ref / anyOf / oneOf / additionalProperties。
			for _, bad := range []string{"$ref", "anyOf", "oneOf", "allOf", "additionalProperties"} {
				if _, exists := prop[bad]; exists {
					t.Errorf("%s.%s: 使用了宿主不支持的 schema 关键字 %s", tool.Name, key, bad)
				}
			}
		}
		for _, req := range tool.InputSchema.Required {
			if _, ok := tool.InputSchema.Properties[req]; !ok {
				t.Errorf("%s: required 引用了不存在的参数 %s", tool.Name, req)
			}
		}
		if _, ok := tool.InputSchema.Properties["connectionId"]; !ok {
			t.Errorf("%s: 未声明 connectionId，宿主不会注入绑定连接", tool.Name)
		}
		readOnly, _ := tool.Annotations["readOnlyHint"].(bool)
		if strings.HasPrefix(tool.Name, "oss_read") || strings.HasPrefix(tool.Name, "oss_list") ||
			strings.HasPrefix(tool.Name, "oss_stat") || strings.HasPrefix(tool.Name, "oss_search") ||
			strings.HasPrefix(tool.Name, "oss_presign") {
			if !readOnly {
				t.Errorf("%s: 读工具必须 readOnlyHint:true，否则每次调用都要人工审批", tool.Name)
			}
		}
		if strings.HasPrefix(tool.Name, "oss_delete") || tool.Name == "oss_move" {
			if readOnly {
				t.Errorf("%s: 高风险工具不能标 readOnlyHint", tool.Name)
			}
			if destructive, _ := tool.Annotations["destructiveHint"].(bool); !destructive {
				t.Errorf("%s: 高风险工具应标 destructiveHint:true", tool.Name)
			}
		}
	}
	if len(mcpToolList) != len(mcpArgMapping) {
		t.Errorf("工具清单 %d 个，参数映射 %d 个，必须一一对应", len(mcpToolList), len(mcpArgMapping))
	}
}

func TestMCPTools_Discovery(t *testing.T) {
	resetSessions()
	t.Cleanup(resetSessions)
	result, rerr := call(t, "mcp/tools", `{"connectionId":"x"}`)
	if rerr != nil {
		t.Fatalf("mcp/tools 失败: %s", rerr.Message)
	}
	m := result.(map[string]interface{})
	tools, ok := m["tools"].([]mcpTool)
	if !ok || len(tools) == 0 {
		t.Fatalf("mcp/tools 返回形状错误: %#v", m["tools"])
	}
}

// TestMCPCall_LifecycleBuildsSession 外部 MCP 调用没有 UI connect，
// 必须从 lifecycle payload 建立会话并完成一次真实读操作。
func TestMCPCall_LifecycleBuildsSession(t *testing.T) {
	resetSessions()
	t.Cleanup(resetSessions)
	url := newSessionTestS3(t, "bucket-mcp", "docs/a.txt", "hello mcp")
	lifecycle := `{
		"provider": {"id":"s3"},
		"connection": {
			"id": "conn-mcp",
			"external_config": {"provider":"s3","endpoint":"` + url + `","access_key_id":"AK","bucket":"bucket-mcp","path_style":true},
			"connection_secrets": {"access_key_secret":"SK"}
		}
	}`
	params := `{
		"tool": "oss_read_text",
		"arguments": {"connectionId":"conn-mcp","path":"docs/a.txt"},
		"lifecycle": ` + lifecycle + `
	}`
	result, rerr := call(t, "mcp/call", params)
	if rerr != nil {
		t.Fatalf("mcp/call 返回 JSON-RPC error（工具错误应在结果里）: %s", rerr.Message)
	}
	res := result.(map[string]interface{})
	if res["isError"] == true {
		t.Fatalf("工具执行失败: %#v", res)
	}
	content := res["content"].([]map[string]interface{})[0]["text"].(string)
	var decoded map[string]interface{}
	if e := json.Unmarshal([]byte(content), &decoded); e != nil {
		t.Fatalf("结果不是 JSON: %q", content)
	}
	if decoded["content"] != "hello mcp" {
		t.Fatalf("读到错误内容: %#v", decoded)
	}
	if getSession("conn-mcp") == nil {
		t.Fatal("lifecycle 未建立会话")
	}
}

// TestMCPCall_SessionRouting 两个连接并存，arguments.connectionId 必须路由到
// 各自会话，不能落到 default（dispatch 从顶层 params 解析不到 MCP 的连接 ID）。
func TestMCPCall_SessionRouting(t *testing.T) {
	resetSessions()
	t.Cleanup(resetSessions)
	urlA := newSessionTestS3(t, "bucket-a", "same.txt", "content-A")
	urlB := newSessionTestS3(t, "bucket-b", "same.txt", "content-B")
	for _, pair := range [][3]string{{"conn-A", urlA, "bucket-a"}, {"conn-B", urlB, "bucket-b"}} {
		_, rerr := call(t, "connection/connect", `{
			"connectionId":"`+pair[0]+`","provider":"s3","endpoint":"`+pair[1]+`",
			"accessKeyId":"AK","accessKeySecret":"SK","bucket":"`+pair[2]+`","pathStyle":true
		}`)
		if rerr != nil {
			t.Fatalf("连接 %s 失败: %s", pair[0], rerr.Message)
		}
	}
	for _, expect := range [][2]string{{"conn-A", "content-A"}, {"conn-B", "content-B"}} {
		params := `{"tool":"oss_read_text","arguments":{"connectionId":"` + expect[0] + `","path":"same.txt"}}`
		result, rerr := call(t, "mcp/call", params)
		if rerr != nil {
			t.Fatalf("%s mcp/call 失败: %s", expect[0], rerr.Message)
		}
		res := result.(map[string]interface{})
		if res["isError"] == true {
			t.Fatalf("%s 工具失败: %#v", expect[0], res)
		}
		text := res["content"].([]map[string]interface{})[0]["text"].(string)
		if !strings.Contains(text, expect[1]) {
			t.Errorf("%s 读到 %q，期望包含 %q", expect[0], text, expect[1])
		}
	}
}

// TestMCPCall_ReadOnlyConnection 只读连接上所有写工具必须被调用层拒绝，
// 且错误以 isError 结果返回。
func TestMCPCall_ReadOnlyConnection(t *testing.T) {
	resetSessions()
	t.Cleanup(resetSessions)
	url := newSessionTestS3(t, "bucket-ro", "a.txt", "x")
	_, rerr := call(t, "connection/connect", `{
		"connectionId":"ro","provider":"s3","endpoint":"`+url+`",
		"accessKeyId":"AK","accessKeySecret":"SK","bucket":"bucket-ro","pathStyle":true,"readOnly":true
	}`)
	if rerr != nil {
		t.Fatalf("连接失败: %s", rerr.Message)
	}
	result, rerr := call(t, "mcp/call", `{
		"tool":"oss_put_text",
		"arguments":{"connectionId":"ro","path":"a.txt","content":"hacked"}
	}`)
	if rerr != nil {
		t.Fatalf("工具错误不应升级为 JSON-RPC error: %s", rerr.Message)
	}
	res := result.(map[string]interface{})
	if res["isError"] != true {
		t.Fatalf("只读连接应拒绝写操作，结果: %#v", res)
	}
}

func TestMCPCall_UnknownToolAndMissingArg(t *testing.T) {
	resetSessions()
	t.Cleanup(resetSessions)
	url := newSessionTestS3(t, "b", "k", "v")
	_, _ = call(t, "connection/connect", `{
		"connectionId":"c","provider":"s3","endpoint":"`+url+`",
		"accessKeyId":"AK","accessKeySecret":"SK","bucket":"b","pathStyle":true
	}`)
	for _, tc := range []struct {
		name   string
		params string
		want   string
	}{
		{"unknown", `{"tool":"oss_frobnicate","arguments":{}}`, "未知工具"},
		{"missing path", `{"tool":"oss_stat","arguments":{"connectionId":"c"}}`, "缺少必填参数"},
	} {
		result, rerr := call(t, "mcp/call", tc.params)
		if rerr != nil {
			t.Fatalf("%s: 不应返回 JSON-RPC error: %s", tc.name, rerr.Message)
		}
		res := result.(map[string]interface{})
		if res["isError"] != true {
			t.Fatalf("%s: 应返回 isError，实际 %#v", tc.name, res)
		}
		text := res["content"].([]map[string]interface{})[0]["text"].(string)
		if !strings.Contains(text, tc.want) {
			t.Errorf("%s: 错误信息 %q 不含 %q", tc.name, text, tc.want)
		}
	}
}

func TestMCPCall_WriteAndStats(t *testing.T) {
	resetSessions()
	t.Cleanup(resetSessions)
	url := newSessionTestS3(t, "bucket-w", "a.txt", "old")
	_, rerr := call(t, "connection/connect", `{
		"connectionId":"w","provider":"s3","endpoint":"`+url+`",
		"accessKeyId":"AK","accessKeySecret":"SK","bucket":"bucket-w","pathStyle":true
	}`)
	if rerr != nil {
		t.Fatalf("连接失败: %s", rerr.Message)
	}
	content := base64.StdEncoding.EncodeToString([]byte("new content"))
	result, rerr := call(t, "mcp/call", `{
		"tool":"oss_put_text",
		"arguments":{"connectionId":"w","path":"a.txt","content":"new content"}
	}`)
	if rerr != nil {
		t.Fatalf("写入失败: %s", rerr.Message)
	}
	if res := result.(map[string]interface{}); res["isError"] == true {
		t.Fatalf("写入工具失败: %#v", res)
	}
	_ = content

	result, rerr = call(t, "mcp/call", `{"tool":"oss_stat","arguments":{"connectionId":"w","path":"a.txt"}}`)
	if rerr != nil {
		t.Fatalf("stat 失败: %s", rerr.Message)
	}
	text := result.(map[string]interface{})["content"].([]map[string]interface{})[0]["text"].(string)
	if !strings.Contains(text, "new content") {
		// stat 不含内容；用 read_text 再确认一次
		result, _ = call(t, "mcp/call", `{"tool":"oss_read_text","arguments":{"connectionId":"w","path":"a.txt"}}`)
		text = result.(map[string]interface{})["content"].([]map[string]interface{})[0]["text"].(string)
		if !strings.Contains(text, "new content") {
			t.Fatalf("写入内容未生效: %q", text)
		}
	}
}

// TestMCPCall_SearchPagination 翻页能拿全：预置 5 个匹配对象，每次只取 2 个，
// 沿 next_marker 翻到 truncated:false，累计应拿到 5 条且无重复。
func TestMCPCall_SearchPagination(t *testing.T) {
	resetSessions()
	t.Cleanup(resetSessions)
	fake := newFakeS3()
	for i := 1; i <= 5; i++ {
		fake.put("bucket-p", fmt.Sprintf("docs/report-%02d.md", i), &fakeS3Object{
			data: []byte("x"), contentType: "text/markdown", etag: "e", modTime: "2026-01-01T00:00:00Z",
		})
	}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	_, rerr := call(t, "connection/connect", `{
		"connectionId":"p","provider":"s3","endpoint":"`+srv.URL+`",
		"accessKeyId":"AK","accessKeySecret":"SK","bucket":"bucket-p","pathStyle":true
	}`)
	if rerr != nil {
		t.Fatalf("连接失败: %s", rerr.Message)
	}

	seen := map[string]bool{}
	marker := ""
	for page := 0; page < 10; page++ {
		args := `{"connectionId":"p","prefix":"docs/","contains":"report","max_results":2`
		if marker != "" {
			args += `,"marker":"` + marker + `"`
		}
		args += `}`
		result, rerr := call(t, "mcp/call", `{"tool":"oss_search","arguments":`+args+`}`)
		if rerr != nil {
			t.Fatalf("第 %d 页 search 失败: %s", page+1, rerr.Message)
		}
		resObj := result.(map[string]interface{})
		if resObj["isError"] == true {
			t.Fatalf("第 %d 页工具失败: %#v", page+1, resObj)
		}
		var pageResult struct {
			Items []struct {
				Key string `json:"key"`
			} `json:"items"`
			Truncated  bool   `json:"truncated"`
			NextMarker string `json:"next_marker"`
			Notice     string `json:"notice"`
		}
		text := resObj["content"].([]map[string]interface{})[0]["text"].(string)
		if e := json.Unmarshal([]byte(text), &pageResult); e != nil {
			t.Fatalf("第 %d 页结果不是 JSON: %q", page+1, text)
		}
		for _, it := range pageResult.Items {
			if seen[it.Key] {
				t.Errorf("第 %d 页出现重复 key: %s", page+1, it.Key)
			}
			seen[it.Key] = true
		}
		if !pageResult.Truncated {
			if pageResult.NextMarker != "" {
				t.Errorf("truncated:false 却返回了 next_marker")
			}
			if len(seen) != 5 {
				t.Errorf("翻页结束只拿到 %d 条，期望 5 条", len(seen))
			}
			break
		}
		if pageResult.NextMarker == "" {
			t.Fatalf("truncated:true 却没给 next_marker，无法继续翻页")
		}
		if !strings.Contains(pageResult.Notice, "不代表对象不存在") {
			t.Errorf("截断页缺不确定性提示，AI 会误判为不存在: %q", pageResult.Notice)
		}
		marker = pageResult.NextMarker
	}
	if len(seen) != 5 {
		t.Fatalf("翻页累计拿到 %d 条，期望 5 条: %v", len(seen), seen)
	}
}

// TestMCPCall_SearchNoFalseTruncation 恰好扫满一页但已到末尾时，truncated 必须
// 为 false（旧实现用 scanned>=阈值 推断，会误报还有下一页，AI 无限翻页）。
func TestMCPCall_SearchNoFalseTruncation(t *testing.T) {
	resetSessions()
	t.Cleanup(resetSessions)
	fake := newFakeS3()
	for i := 1; i <= 2; i++ {
		fake.put("bucket-t", fmt.Sprintf("docs/f%02d.txt", i), &fakeS3Object{
			data: []byte("x"), contentType: "text/plain", etag: "e", modTime: "2026-01-01T00:00:00Z",
		})
	}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	_, rerr := call(t, "connection/connect", `{
		"connectionId":"t","provider":"s3","endpoint":"`+srv.URL+`",
		"accessKeyId":"AK","accessKeySecret":"SK","bucket":"bucket-t","pathStyle":true
	}`)
	if rerr != nil {
		t.Fatalf("连接失败: %s", rerr.Message)
	}
	// max_results=2，正好等于对象总数：扫满但仍到底。
	result, rerr := call(t, "mcp/call", `{
		"tool":"oss_search",
		"arguments":{"connectionId":"t","prefix":"docs/","max_results":2}
	}`)
	if rerr != nil {
		t.Fatalf("search 失败: %s", rerr.Message)
	}
	text := result.(map[string]interface{})["content"].([]map[string]interface{})[0]["text"].(string)
	var got struct {
		Truncated  bool   `json:"truncated"`
		NextMarker string `json:"next_marker"`
		Scanned    int    `json:"scanned"`
	}
	if e := json.Unmarshal([]byte(text), &got); e != nil {
		t.Fatalf("结果不是 JSON: %q", text)
	}
	if got.Truncated || got.NextMarker != "" {
		t.Fatalf("扫满但已到底却误报 truncated: %#v", got)
	}
	if got.Scanned != 2 {
		t.Errorf("scanned=%d，期望 2", got.Scanned)
	}
}

func TestMCPCall_SearchAndRecursiveList(t *testing.T) {
	resetSessions()
	t.Cleanup(resetSessions)
	url := newSessionTestS3(t, "bucket-s", "docs/report.md", "report")
	_, rerr := call(t, "connection/connect", `{
		"connectionId":"s","provider":"s3","endpoint":"`+url+`",
		"accessKeyId":"AK","accessKeySecret":"SK","bucket":"bucket-s","pathStyle":true
	}`)
	if rerr != nil {
		t.Fatalf("连接失败: %s", rerr.Message)
	}
	result, rerr := call(t, "mcp/call", `{
		"tool":"oss_search",
		"arguments":{"connectionId":"s","prefix":"docs/","contains":"REPORT"}
	}`)
	if rerr != nil {
		t.Fatalf("search 失败: %s", rerr.Message)
	}
	res := result.(map[string]interface{})
	if res["isError"] == true {
		t.Fatalf("search 工具失败: %#v", res)
	}
	text := res["content"].([]map[string]interface{})[0]["text"].(string)
	if !strings.Contains(text, "docs/report.md") {
		t.Fatalf("search 未命中: %q", text)
	}

	// delimiter 显式空串 = 递归列举，必须返回完整 key 而非折叠目录。
	result, rerr = call(t, "mcp/call", `{
		"tool":"oss_list",
		"arguments":{"connectionId":"s","prefix":"docs/","delimiter":""}
	}`)
	if rerr != nil {
		t.Fatalf("list 失败: %s", rerr.Message)
	}
	text = result.(map[string]interface{})["content"].([]map[string]interface{})[0]["text"].(string)
	if !strings.Contains(text, "docs/report.md") {
		t.Fatalf("递归列举未返回完整 key: %q", text)
	}
}
