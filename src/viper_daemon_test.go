package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"aionc/internal/viperrun"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestViperServerHTTPClientAndEventStreamParsing(t *testing.T) {
	origClient := viperrun.SetDaemonHTTPClient(nil)
	defer func() { viperrun.SetDaemonHTTPClient(origClient) }()

	discarded := false
	mode := "ok"
	viperrun.SetDaemonHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			resp := func(code int, body string) *http.Response {
				return &http.Response{
					StatusCode: code,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     make(http.Header),
				}
			}
			switch {
			case r.Method == "POST" && r.URL.Path == "/verify":
				var req struct {
					Arg string `json:"arg"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				if !strings.Contains(req.Arg, "--exhaleMode=2") || !strings.Contains(req.Arg, "--counterexample=variables") {
					t.Errorf("unexpected Silicon arg: %q", req.Arg)
				}
				return resp(http.StatusOK, `{"ast_id":1,"id":7}`), nil
			case r.Method == "GET" && r.URL.Path == "/verify/7":
				if mode == "ok" {
					return resp(http.StatusOK,
						`{"msg_type":"ast_construction_result","msg_body":{"status":"success","details":{"time":3}}}`+"\n"+
							`{"msg_type":"verification_result","msg_body":{"kind":"overall","status":"success","verifier":"silicon","details":{"time":42}}}`+"\n",
					), nil
				} else if mode == "fail" {
					return resp(http.StatusOK,
						`{"msg_type":"ast_construction_result","msg_body":{"status":"success","details":{"time":3}}}`+"\n"+
							`{"msg_type":"verification_result","msg_body":{"kind":"overall","status":"failure","verifier":"silicon","details":{"time":55,"result":{"type":"error","errors":[{"text":"Postcondition of fn_bad might not hold. Assertion r > x + 5 might not hold. (unit.vpr@14.11--14.20)","position":{"start":"14:11","end":"14:20"},"counterexamples":[{"model":{"x":{"type":"constant_entry","value":"0"},"res0":{"type":"constant_entry","value":"1"}}}]}]}}}}`+"\n",
					), nil
				}
				return resp(http.StatusOK,
					`{"msg_type":"exception_report","msg_body":{"message":"prover crash"}}`+"\n",
				), nil
			case r.Method == "GET" && r.URL.Path == "/discard/7":
				discarded = true
				return resp(http.StatusOK, `{}`), nil
			default:
				return resp(http.StatusNotFound, `not found`), nil
			}
		}),
	})

	// 1. Success path
	out, _, code, err := queryViperServerHTTP("http://127.0.0.1:65432", "/tmp/unit.vpr", "silicon", "/opt/homebrew/bin/z3")
	if err != nil || code != 0 || !strings.Contains(out, "found 0 errors") {
		t.Fatalf("expected success, got code=%d err=%v out=%q", code, err, out)
	}
	if !discarded {
		t.Fatalf("expected /discard/7 to be called after reading verification stream")
	}

	// 2. Failure path with Z3 counterexample
	mode = "fail"
	out2, _, code2, err2 := queryViperServerHTTP("http://127.0.0.1:65432", "/tmp/unit.vpr", "silicon", "/opt/homebrew/bin/z3")
	if err2 != nil || code2 != 1 {
		t.Fatalf("expected verification failure exit 1, got code=%d err=%v out=%q", code2, err2, out2)
	}
	if !strings.Contains(out2, "(unit.vpr@14.11--14.20)") || !strings.Contains(out2, "x -> 0") || !strings.Contains(out2, "res0 -> 1") {
		t.Fatalf("expected mapped error + counterexample in output:\n%s", out2)
	}

	// 3. Exception report path
	mode = "exc"
	out3, _, code3, err3 := queryViperServerHTTP("http://127.0.0.1:65432", "/tmp/unit.vpr", "silicon", "/opt/homebrew/bin/z3")
	if err3 != nil || code3 != 1 || !strings.Contains(out3, "prover crash") {
		t.Fatalf("expected exception report exit 1, got code=%d err=%v out=%q", code3, err3, out3)
	}
}
