package main

// rpc_mcp.go — 宿主 AI / 外部 dbx-mcp 的 MCP 工具桥。
//
// 协议（见 t8y2/dbx plugins/README.md "Tools for the built-in AI assistant"）：
//   mcp/tools  params {"connectionId":"..."} → {tools:[{name,description,inputSchema,annotations}]}
//   mcp/call   params {"tool":"...","arguments":{...},"lifecycle":{...}}
//              → MCP CallToolResult {content:[{type:"text",text:"..."}],isError:false}
//
// 三个必须处理对的点：
//  1. 会话路由：宿主把绑定的 connectionId 注入 tools 的 arguments，而 dispatch
//     解析的是请求顶层 params —— 顶层没有它，会落到 default 会话。handler 内
//     必须从 arguments/lifecycle 重新解析并覆盖 currentConn（主循环串行，安全）。
//  2. 会话建立：外部 MCP 调用不会先走 UI 的 connection/connect，lifecycle 就是
//     connection/connect 的 payload（凭据已由宿主解析）。这里用 parseConn +
//     newDriver + putSession 建会话，不走 handleConnectionConnect——后者会
//     预热 Windows 目录选择器（PowerShell 子进程），AI 调用白白付出这个开销。
//  3. 结果形状：工具级失败不能返回 JSON-RPC error，必须返回 isError:true 的
//     CallToolResult，否则 AI 看不到错误信息、无法自我纠正。
//
// 安全边界复用已有的两层：连接级 object_prefix 在驱动层硬约束 key（AI 无法用
// ".." 越出授权前缀），read_only 由 requireWritable() 在 handler 层拦截。
// 因此 manifest 不再声明 mcp scope——scope 省略时宿主会返回 SCOPE_REQUIRED，
// 反而会把正常的 oss_stat/oss_read_text 调用卡死。

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ---------- 工具清单 ----------

type mcpInputSchema struct {
	Type       string                 `json:"type"`
	Properties map[string]interface{} `json:"properties"`
	Required   []string               `json:"required,omitempty"`
}

type mcpTool struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema mcpInputSchema         `json:"inputSchema"`
	Annotations map[string]interface{} `json:"annotations"`
}

func mcpStringProp(desc string) map[string]interface{} {
	return map[string]interface{}{"type": "string", "description": desc}
}

func mcpIntProp(desc string, min, max int) map[string]interface{} {
	return map[string]interface{}{
		"type": "integer", "description": desc,
		"minimum": min, "maximum": max,
	}
}

// mcpProps 给每个工具附上 connectionId —— 宿主只在插件 schema 声明它时
// 才把绑定连接 ID 注入 arguments，并从模型可见 schema 里移除它。
func mcpProps(props map[string]interface{}, required ...string) mcpInputSchema {
	props["connectionId"] = mcpStringProp("连接 ID（宿主注入，无需填写）")
	return mcpInputSchema{Type: "object", Properties: props, Required: required}
}

func mcpAnnotations(title string, readOnly, destructive bool) map[string]interface{} {
	return map[string]interface{}{
		"title": title,
		// 内置 AI 只在这个 hint 为 true 时免审批直接执行。
		"readOnlyHint":    readOnly,
		"destructiveHint": destructive,
		"openWorldHint":   true,
	}
}

// mcpToolList 是静态清单：工具能力不随连接变化，只读连接在 handler 层拒绝写操作。
var mcpToolList = []mcpTool{
	{
		Name:        "oss_list_buckets",
		Description: "列出当前连接可访问的所有存储桶。",
		InputSchema: mcpProps(map[string]interface{}{}),
		Annotations: mcpAnnotations("列出存储桶", true, false),
	},
	{
		Name:        "oss_list",
		Description: "列举对象。delimiter=/ 时按目录折叠；递归列举用 delimiter=空字符串。返回 is_truncated 与 next_marker 供分页。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket":    mcpStringProp("桶名，留空用连接默认桶"),
			"prefix":    mcpStringProp("对象前缀（相对连接前缀）"),
			"delimiter": mcpStringProp("目录分隔符，默认 /；传空字符串表示递归列出全部对象"),
			"max_keys":  mcpIntProp("单页最多返回条数，1-1000，默认 200", 1, 1000),
			"marker":    mcpStringProp("上一页返回的 next_marker，用于翻页"),
		}),
		Annotations: mcpAnnotations("列举对象", true, false),
	},
	{
		Name:        "oss_stat",
		Description: "查询单个对象的元数据：大小、MIME、修改时间、ETag、存储类别等。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket": mcpStringProp("桶名，留空用连接默认桶"),
			"path":   mcpStringProp("对象完整 key"),
		}, "path"),
		Annotations: mcpAnnotations("查询对象元数据", true, false),
	},
	{
		Name:        "oss_read_text",
		Description: "读取对象的文本片段（最多 64KB）。返回 content 为 UTF-8 文本；二进制对象会返回 base64 提示。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket": mcpStringProp("桶名，留空用连接默认桶"),
			"path":   mcpStringProp("对象完整 key"),
			"offset": mcpIntProp("起始字节偏移，默认 0", 0, 1<<40),
			"limit":  mcpIntProp("读取字节数，1-65536，默认 8192", 1, 65536),
		}, "path"),
		Annotations: mcpAnnotations("读取对象文本", true, false),
	},
	{
		Name: "oss_search",
		Description: "在指定前缀下递归搜索对象，按文件名子串过滤（大小写不敏感）。" +
			"单次扫描 max_results 个对象（≤200），未扫完时返回 truncated:true 与 next_marker；" +
			"把 next_marker 作为 marker 再次调用可继续，直到 truncated:false 才算搜索完毕——" +
			"未在已扫描部分找到，不代表对象不存在。" +
			"已知完整 key 请用 oss_stat（精确、O(1)）；已知目录请用 oss_list 指定 prefix；只有模糊关键词才用本工具。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket":      mcpStringProp("桶名，留空用连接默认桶"),
			"prefix":      mcpStringProp("搜索起始前缀，留空为整个桶（受连接前缀约束）"),
			"contains":    mcpStringProp("文件名需包含的子串，留空返回全部对象"),
			"max_results": mcpIntProp("单次最多返回条数，1-200，默认 50", 1, 200),
			"marker":      mcpStringProp("上一页返回的 next_marker；翻页时原样传入，首次搜索留空"),
		}),
		Annotations: mcpAnnotations("搜索对象", true, false),
	},
	{
		Name:        "oss_presign",
		Description: "生成对象的预签名下载 URL（GET），有效期最多 3600 秒。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket":  mcpStringProp("桶名，留空用连接默认桶"),
			"path":    mcpStringProp("对象完整 key"),
			"expires": mcpIntProp("有效期秒数，60-3600，默认 3600", 60, 3600),
		}, "path"),
		Annotations: mcpAnnotations("生成分享链接", true, false),
	},
	{
		Name:        "oss_put_text",
		Description: "把 UTF-8 文本写入对象（覆盖写）。会触发宿主的写操作审批。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket":  mcpStringProp("桶名，留空用连接默认桶"),
			"path":    mcpStringProp("对象完整 key"),
			"content": mcpStringProp("要写入的文本内容"),
			"mime":    mcpStringProp("MIME 类型，默认 text/plain"),
		}, "path", "content"),
		Annotations: mcpAnnotations("写入文本对象", false, false),
	},
	{
		Name:        "oss_upload_file",
		Description: "从 DBX 所在机器上传单个本地文件。仅上传用户指定的文件，默认检查并拒绝同名对象。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket":     mcpStringProp("桶名，留空用连接默认桶"),
			"path":       mcpStringProp("目标对象 key，相对连接前缀，含文件名"),
			"local_path": mcpStringProp("本地普通文件的绝对路径，限用户主目录或系统临时目录内"),
			"mime":       mcpStringProp("MIME 类型，默认按本地文件扩展名推断"),
			"overwrite":  map[string]interface{}{"type": "boolean", "description": "仅在用户明确同意覆盖同名对象时设为 true，默认 false"},
		}, "path", "local_path"),
		Annotations: mcpAnnotations("上传本地文件", false, true),
	},
	{
		Name:        "oss_download_file",
		Description: "下载单个完整对象到 DBX 所在机器，返回实际文件路径和字节数。允许只读连接下载，不覆盖已有文件。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket":     mcpStringProp("桶名，留空用连接默认桶"),
			"path":       mcpStringProp("源对象 key，相对连接前缀，含文件名"),
			"local_path": mcpStringProp("目标文件绝对路径，限用户主目录或系统临时目录内。省略时按对象文件名保存到默认下载目录"),
		}, "path"),
		Annotations: mcpAnnotations("下载到本地文件", false, false),
	},
	{
		Name:        "oss_copy",
		Description: "在同一桶内复制单个对象；目标已存在时报错，不覆盖。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket": mcpStringProp("桶名，留空用连接默认桶"),
			"from":   mcpStringProp("源对象 key"),
			"to":     mcpStringProp("目标对象 key"),
		}, "from", "to"),
		Annotations: mcpAnnotations("复制对象", false, false),
	},
	{
		Name:        "oss_move",
		Description: "移动/重命名单个对象（复制后删除源）。属高风险操作，会触发宿主确认。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket": mcpStringProp("桶名，留空用连接默认桶"),
			"from":   mcpStringProp("源对象 key"),
			"to":     mcpStringProp("目标对象 key"),
		}, "from", "to"),
		Annotations: mcpAnnotations("移动对象", false, true),
	},
	{
		Name:        "oss_set_meta",
		Description: "修改对象的 Content-Type / Content-Disposition / Cache-Control（留空表示不改该项）。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket":              mcpStringProp("桶名，留空用连接默认桶"),
			"path":                mcpStringProp("对象完整 key"),
			"content_type":        mcpStringProp("新的 Content-Type"),
			"content_disposition": mcpStringProp("新的 Content-Disposition"),
			"cache_control":       mcpStringProp("新的 Cache-Control"),
		}, "path"),
		Annotations: mcpAnnotations("修改对象元数据", false, false),
	},
	{
		Name:        "oss_delete",
		Description: "删除单个对象。属高风险操作，会触发宿主确认。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket": mcpStringProp("桶名，留空用连接默认桶"),
			"path":   mcpStringProp("对象完整 key"),
		}, "path"),
		Annotations: mcpAnnotations("删除对象", false, true),
	},
	{
		Name:        "oss_delete_prefix",
		Description: "递归删除一个前缀（目录）下的全部对象。属高风险批量操作，会触发宿主确认。",
		InputSchema: mcpProps(map[string]interface{}{
			"bucket": mcpStringProp("桶名，留空用连接默认桶"),
			"prefix": mcpStringProp("要删除的目录前缀"),
		}, "prefix"),
		Annotations: mcpAnnotations("递归删除目录", false, true),
	},
}

func handleMCPTools(_ json.RawMessage) (interface{}, *RPCError) {
	return map[string]interface{}{"tools": mcpToolList}, nil
}

// 工具参数（snake_case，符合宿主的参数名正则）→ 既有 RPC handler 参数（camelCase）。
var mcpArgMapping = map[string]map[string]string{
	"oss_list_buckets":  {},
	"oss_list":          {"bucket": "bucket", "prefix": "prefix", "delimiter": "delimiter", "max_keys": "maxKeys", "marker": "marker"},
	"oss_stat":          {"bucket": "bucket", "path": "path"},
	"oss_read_text":     {"bucket": "bucket", "path": "path", "offset": "offset", "limit": "limit"},
	"oss_search":        {"bucket": "bucket", "prefix": "prefix", "contains": "contains", "max_results": "maxResults", "marker": "marker"},
	"oss_presign":       {"bucket": "bucket", "path": "path", "expires": "expires"},
	"oss_put_text":      {"bucket": "bucket", "path": "path", "content": "content", "mime": "mime"},
	"oss_upload_file":   {"bucket": "bucket", "path": "path", "local_path": "localPath", "mime": "mime", "overwrite": "overwrite"},
	"oss_download_file": {"bucket": "bucket", "path": "path", "local_path": "localPath"},
	"oss_copy":          {"bucket": "bucket", "from": "from", "to": "to"},
	"oss_move":          {"bucket": "bucket", "from": "from", "to": "to"},
	"oss_set_meta":      {"bucket": "bucket", "path": "path", "content_type": "contentType", "content_disposition": "contentDisposition", "cache_control": "cacheControl"},
	"oss_delete":        {"bucket": "bucket", "path": "path"},
	"oss_delete_prefix": {"bucket": "bucket", "prefix": "path"}, // delete_dir 的入参名叫 path
}

func mcpString(args map[string]interface{}, key string) string {
	if s, ok := args[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func mcpInt(args map[string]interface{}, key string, def, min, max int) int {
	n := def
	switch v := args[key].(type) {
	case float64:
		n = int(v)
	case int:
		n = v
	case json.Number:
		if i, e := v.Int64(); e == nil {
			n = int(i)
		}
	}
	if n < min {
		n = min
	}
	if n > max {
		n = max
	}
	return n
}

// mcpRPCParams 按工具映射表把 arguments 转成既有 handler 期望的参数对象，
// 并透传宿主注入的 connectionId（让 handler 内的会话路由与外层一致）。
func mcpRPCParams(args map[string]interface{}, tool string) json.RawMessage {
	out := map[string]interface{}{}
	for k, v := range args {
		if name, ok := mcpArgMapping[tool][k]; ok {
			out[name] = v
		}
	}
	if id, ok := args["connectionId"]; ok {
		out["connectionId"] = id
	}
	b, _ := json.Marshal(out)
	return b
}

func mcpConnID(args map[string]interface{}, lifecycle json.RawMessage) string {
	if id := mcpString(args, "connectionId"); id != "" {
		return id
	}
	var lc struct {
		Connection struct {
			ID string `json:"id"`
		} `json:"connection"`
	}
	if json.Unmarshal(lifecycle, &lc) == nil {
		if id := strings.TrimSpace(lc.Connection.ID); id != "" {
			return id
		}
	}
	return defaultConnID
}

// ensureMcpSession 按需建立会话。已有会话直接复用——避免每次 AI 调用都重建
// SDK client（也避免在 AI 场景里触发 warmPicker 的 PowerShell 预热）。
func ensureMcpSession(lifecycle json.RawMessage, connID string) *RPCError {
	if s := getSession(connID); s != nil && s.driver != nil {
		return nil
	}
	if len(lifecycle) == 0 || string(lifecycle) == "null" {
		return &RPCError{Code: -32000, Message: "连接尚未打开，且本次调用未携带 lifecycle"}
	}
	c, rerr := parseConn(lifecycle)
	if rerr != nil {
		return rerr
	}
	d, e := newDriver(c)
	if e != nil {
		return &RPCError{Code: -32000, Message: "连接失败: " + e.Error()}
	}
	putSession(connID, c, d)
	return nil
}

// ---------- CallToolResult ----------

func mcpToolResult(text string, isError bool) map[string]interface{} {
	return map[string]interface{}{
		"content": []map[string]interface{}{{"type": "text", "text": text}},
		"isError": isError,
	}
}

func mcpErrorResult(msg string) map[string]interface{} {
	return mcpToolResult(msg, true)
}

func mcpJSONResult(v interface{}) map[string]interface{} {
	b, e := json.Marshal(v)
	if e != nil {
		return mcpErrorResult("结果序列化失败: " + e.Error())
	}
	return mcpToolResult(string(b), false)
}

// mcpTextResult 把 objects/read 的 base64 转成可读文本。二进制内容不硬塞给
// 模型，明确标注并回传 base64，由模型决定是否换用下载链接。
func mcpTextResult(v interface{}) map[string]interface{} {
	m, ok := v.(map[string]interface{})
	if !ok {
		return mcpJSONResult(v)
	}
	encoded, _ := m["content"].(string)
	data, e := base64.StdEncoding.DecodeString(encoded)
	if e != nil {
		return mcpErrorResult("读取结果解码失败: " + e.Error())
	}
	out := map[string]interface{}{
		"size": m["size"],
		"mime": m["mime"],
	}
	if utf8.Valid(data) {
		out["content"] = string(data)
		out["encoding"] = "utf-8"
	} else {
		out["content"] = encoded
		out["encoding"] = "base64"
		out["note"] = "二进制对象，已返回 base64"
	}
	return mcpJSONResult(out)
}

// mcpList 列举对象。与 handleObjectsList 的差别只在 delimiter：这里保留
// 「显式空串 = 递归」的语义（handler 会把它兜底成 "/"）。
func mcpList(args map[string]interface{}) (interface{}, *RPCError) {
	d, rerr := getDriver()
	if rerr != nil {
		return nil, rerr
	}
	delimiter := "/"
	if _, exists := args["delimiter"]; exists {
		delimiter = mcpString(args, "delimiter")
	}
	page, e := d.ListObjects(ListReq{
		Bucket:    mcpString(args, "bucket"),
		Prefix:    mcpString(args, "prefix"),
		Delimiter: delimiter,
		Token:     mcpString(args, "marker"),
		MaxKeys:   mcpInt(args, "max_keys", 200, 1, 1000),
	})
	if e != nil {
		return nil, &RPCError{Code: -32000, Message: "列举失败: " + e.Error()}
	}
	items := page.Items
	if items == nil {
		items = []ListItem{}
	}
	return map[string]interface{}{
		"items":        items,
		"is_truncated": page.Truncated,
		"next_marker":  page.NextToken,
		"prefix":       mcpString(args, "prefix"),
		"delimiter":    delimiter,
	}, nil
}

// mcpSearch 递归列举并做子串过滤。单次调用只做一次 ListObjects，页大小就是
// max_results（≤200），因此耗时恒定在「一次列举」——宿主对 mcp/call 的超时
// 是 120 秒，不在这里循环翻页。要拿全结果，调用方把 next_marker 作为 marker
// 再次调用，直到 truncated:false。
//
// truncated 严格由服务端游标判定（page.Truncated && NextToken != ""），不再用
// 「扫描数达到某阈值」推断——后者会把恰好扫满一页但已到底的情况误报为有更多。
func mcpSearch(args map[string]interface{}) (interface{}, *RPCError) {
	max := mcpInt(args, "max_results", 50, 1, 200)
	contains := mcpString(args, "contains")
	d, rerr := getDriver()
	if rerr != nil {
		return nil, rerr
	}
	page, e := d.ListObjects(ListReq{
		Bucket:    mcpString(args, "bucket"),
		Prefix:    mcpString(args, "prefix"),
		Recursive: true,
		Token:     mcpString(args, "marker"),
		MaxKeys:   max,
	})
	if e != nil {
		return nil, &RPCError{Code: -32000, Message: "搜索失败: " + e.Error()}
	}
	items := []map[string]interface{}{}
	for _, it := range page.Items {
		if it.IsDir {
			continue
		}
		if contains != "" && !strings.Contains(strings.ToLower(it.Name), strings.ToLower(contains)) {
			continue
		}
		items = append(items, map[string]interface{}{
			"key": it.Name, "size": it.Size, "mime": it.Mime, "modified": it.Modified,
		})
	}

	truncated := page.Truncated && page.NextToken != ""
	result := map[string]interface{}{
		"items":     items,
		"scanned":   len(page.Items),
		"truncated": truncated,
	}
	if truncated {
		result["next_marker"] = page.NextToken
		// 这句是给模型看的：truncated 字段是机器读的，这段自然语言保证模型
		// 不会把「本页没找到」误判成「对象不存在」。
		result["notice"] = fmt.Sprintf(
			"仅扫描了本页 %d 个对象，搜索结果不完整；未找到不代表对象不存在。"+
				"把 next_marker 作为 marker 再次调用可继续，直到 truncated:false 才算搜完。"+
				"若已知完整 key，改用 oss_stat 精确查询。",
			len(page.Items))
	} else if len(items) == 0 {
		result["notice"] = fmt.Sprintf(
			"已扫描完当前前缀下全部 %d 个对象，未找到匹配项。"+
				"若你已知完整 key，可用 oss_stat 再做一次精确确认。",
			len(page.Items))
	}
	return result, nil
}

func handleMCPCall(params json.RawMessage) (interface{}, *RPCError) {
	var p struct {
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
		Lifecycle json.RawMessage `json:"lifecycle"`
	}
	if e := json.Unmarshal(params, &p); e != nil {
		return nil, &RPCError{Code: -32602, Message: "invalid params"}
	}
	if strings.TrimSpace(p.Tool) == "" {
		return nil, &RPCError{Code: -32602, Message: "tool 不能为空"}
	}
	if _, ok := mcpArgMapping[p.Tool]; !ok {
		return mcpErrorResult("未知工具: " + p.Tool), nil
	}

	args := map[string]interface{}{}
	if len(p.Arguments) > 0 && string(p.Arguments) != "null" {
		if e := json.Unmarshal(p.Arguments, &args); e != nil || args == nil {
			return mcpErrorResult("arguments 必须是 JSON 对象"), nil
		}
	}

	// 覆盖 dispatch 从顶层 params 解析出的 currentConn（MCP 的连接 ID 在 arguments 里）。
	currentConn = mcpConnID(args, p.Lifecycle)
	if rerr := ensureMcpSession(p.Lifecycle, currentConn); rerr != nil {
		return mcpErrorResult(rerr.Message), nil
	}

	// 校验必填参数，错误同样作为工具结果返回，让模型能自我纠正。
	for _, tool := range mcpToolList {
		if tool.Name != p.Tool {
			continue
		}
		for _, key := range tool.InputSchema.Required {
			if mcpString(args, key) == "" {
				return mcpErrorResult(fmt.Sprintf("缺少必填参数: %s", key)), nil
			}
		}
		break
	}

	rpcParams := mcpRPCParams(args, p.Tool)
	var result interface{}
	var rerr *RPCError
	switch p.Tool {
	case "oss_list_buckets":
		result, rerr = handleBucketsList(rpcParams)
	case "oss_list":
		// handleObjectsList 会把空 delimiter 兜底成 "/"，所以这里直接调驱动，
		// 保留「显式空串 = 递归列举」的语义，返回形状与 objects/list 一致。
		result, rerr = mcpList(args)
	case "oss_stat":
		result, rerr = handleObjectsStat(rpcParams)
	case "oss_read_text":
		var rp ReadParams
		_ = json.Unmarshal(rpcParams, &rp)
		rp.Offset = int64(mcpInt(args, "offset", 0, 0, 1<<40))
		rp.Limit = mcpInt(args, "limit", 8192, 1, 65536)
		b, _ := json.Marshal(rp)
		result, rerr = handleObjectsRead(b)
		if rerr == nil {
			return mcpTextResult(result), nil
		}
	case "oss_search":
		result, rerr = mcpSearch(args)
	case "oss_presign":
		var pp PresignParams
		_ = json.Unmarshal(rpcParams, &pp)
		pp.Expires = int64(mcpInt(args, "expires", 3600, 60, 3600))
		b, _ := json.Marshal(pp)
		result, rerr = handleObjectsPresign(b)
	case "oss_put_text":
		var wp WriteParams
		_ = json.Unmarshal(rpcParams, &wp)
		wp.Content = base64.StdEncoding.EncodeToString([]byte(mcpString(args, "content")))
		if mime := mcpString(args, "mime"); mime != "" {
			wp.Mime = mime
		}
		b, _ := json.Marshal(wp)
		result, rerr = handleObjectsWrite(b)
	case "oss_upload_file":
		result, rerr = mcpUploadFile(rpcParams)
	case "oss_download_file":
		result, rerr = mcpDownloadFile(rpcParams)
	case "oss_copy":
		result, rerr = handleObjectsCopy(rpcParams)
	case "oss_move":
		result, rerr = handleObjectsMove(rpcParams)
	case "oss_set_meta":
		result, rerr = handleObjectsSetMeta(rpcParams)
	case "oss_delete":
		result, rerr = handleObjectsDelete(rpcParams)
	case "oss_delete_prefix":
		result, rerr = handleObjectsDeleteDir(rpcParams)
	}
	if rerr != nil {
		return mcpErrorResult(rerr.Message), nil
	}
	return mcpJSONResult(result), nil
}
