package main

import (
	"strings"
	"testing"
)

// A `nopanic` function may read outside bytes with each of these: no input can stop the program.
func TestReadersOfOutsideBytesAreNopanic(t *testing.T) {
	calls := map[string]string{
		"std/encoding/json": `    _ = json.Valid(raw)
    match json.Parse(raw) {
        Ok(v) => {
            a, ok := v.Get("k")
            if ok { _, _ = a.AsI64() }
        }
        Err(_) => { }
    }
`,
		"std/http": `    _, _ = http.ParseRequestChecked(raw)
    _, _ = http.ParseResponseChecked(raw, false)
    _, _ = http.DecodeChunked(raw)
    _ = http.ParseRequest(raw)
    _ = http.ParseResponse(raw)
    var f = http.RequestFramer(1000)
    f.FeedStr(raw)
    if f.Advance(true) == 1 {
        _ = f.Request()
        f.Next()
    }
    var g = http.ResponseFramer(1000, false)
    g.Feed(b)
    if g.Advance(false) == 1 { _ = g.Response() }
`,
		"std/ws": "    _, _, _ = ws.WsDecodeFrame(b)\n",
		"std/proto": `    var r = proto.ReaderNew(b)
    for !proto.ReaderEOF(r) {
        _, w, ok := proto.ReadTag(mut r)
        if !ok || !proto.SkipField(mut r, w) { return }
        _, _ = proto.ReadUvarint(mut r)
        _, _ = proto.ReadSint64(mut r)
        _, _ = proto.ReadBool(mut r)
        _, _ = proto.ReadFixed32(mut r)
        _, _ = proto.ReadFixed64(mut r)
        _, _ = proto.ReadBytes(mut r)
        _, _ = proto.ReadString(mut r)
        _, _ = proto.ReadPackedVarints(mut r)
    }
`,
	}
	for path, body := range calls {
		path, body := path, body
		t.Run(path[strings.LastIndexByte(path, '/')+1:], func(t *testing.T) {
			t.Parallel()
			src := "package main\nimport \"" + path + "\"\nfunc read(raw str, b []u8)\n    nopanic\n{\n" + body +
				"}\nfunc main() i64 {\n    s := \"5\\r\\n{[:\\\\u\"\n    read(s, str_to_bytes(s))\n    print_str(\"ok\")\n    return 0\n}\n"
			if out, d := runM84Program(t, src, false); d != nil || out != "ok" {
				t.Errorf("out %q, diagnostic %+v", out, d)
			}
		})
	}
}
