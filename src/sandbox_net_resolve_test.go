//go:build unix

package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The runtime's internal-address classifier, checked on literal IPs (no network needed).
func TestSandboxNetInternalAddrClass(t *testing.T) {
	cases := map[string]int{
		"0.0.0.0": 1, "127.0.0.1": 1, "127.9.9.9": 1, "10.1.2.3": 1, "172.16.0.1": 1, "172.31.255.255": 1,
		"192.168.1.1": 1, "169.254.169.254": 1, "100.64.0.1": 1, "224.0.0.1": 1, "255.255.255.255": 1,
		"8.8.8.8": 0, "1.1.1.1": 0, "172.32.0.1": 0, "192.169.0.1": 0, "100.128.0.1": 0, "93.184.216.34": 0,
		"::": 1, "::1": 1, "fc00::1": 1, "fdff::1": 1, "fe80::1": 1, "febf::1": 1, "ff02::1": 1,
		"::ffff:127.0.0.1": 1, "::ffff:169.254.169.254": 1, "64:ff9b::a00:1": 1,
		"2001:4860:4860::8888": 0, "::ffff:8.8.8.8": 0, "2606:4700::1111": 0,
	}
	var calls strings.Builder
	for ip := range cases {
		fmt.Fprintf(&calls, "    show(%q);\n", ip)
	}
	src := `#include <stdio.h>
#include <string.h>
#include <stdint.h>
#include <arpa/inet.h>
#include <netinet/in.h>
` + aionCNetAddrClass + `
static void show(const char* s) {
    struct in_addr a4;
    struct in6_addr a6;
    if (inet_pton(AF_INET, s, &a4) == 1) printf("%s %d\n", s, aion_net_ip4_internal(ntohl(a4.s_addr)));
    else if (inet_pton(AF_INET6, s, &a6) == 1) printf("%s %d\n", s, aion_net_ip6_internal(a6.s6_addr));
    else printf("%s bad\n", s);
}
int main(void) {
` + calls.String() + `    return 0;
}
`
	cc, err := findCCompiler()
	if err != nil {
		t.Fatalf("findCCompiler: %v", err)
	}
	td := t.TempDir()
	cPath, bin := filepath.Join(td, "cls.c"), filepath.Join(td, "cls")
	if err := os.WriteFile(cPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, cerr := exec.Command(cc, "-std=c11", "-D_DEFAULT_SOURCE", "-Wall", "-Werror", cPath, "-o", bin).CombinedOutput(); cerr != nil {
		t.Fatalf("compile classifier: %v\n%s", cerr, out)
	}
	out, err := exec.Command(bin).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			got[f[0]] = f[1]
		}
	}
	for ip, want := range cases {
		if got[ip] != fmt.Sprint(want) {
			t.Errorf("internal(%s) = %q, want %d", ip, got[ip], want)
		}
	}
}

// An allowlisted name that resolves to an internal address is refused unless that IP or
// "localhost" is itself allowlisted. "127.1" resolves to 127.0.0.1 without any DNS server.
func TestSandboxNetResolvedInternalAddrRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			_, _ = c.Write([]byte("PONG_RESOLVED"))
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	prog := func(host string) string {
		return fmt.Sprintf(`package main
func main(os OS) i64 {
    n := os.net()
    io := os.io()
    fd := n.connect(%q, %s)
    if fd <= 0 {
        io.println("connect_failed")
        return 0
    }
    msg := n.read(fd, 64)
    _ = n.close(fd)
    io.println(msg)
    return 0
}
`, host, port)
	}
	run := func(host string, allow ...string) SandboxResult {
		p := defaultSandboxPolicy()
		_ = p.applyAllowCaps("io,net")
		p.NetAllow = allow
		return runSandboxSnippet(t, prog(host), p)
	}

	res := run("127.1", "127.1:"+port)
	if res.OK || !strings.Contains(res.Stderr, "resolves to an internal") {
		t.Fatalf("127.1 -> 127.0.0.1 must be refused as an internal address, got %+v", res)
	}
	res = run("127.1", "127.1:"+port, "127.0.0.1:"+port)
	if !res.OK || strings.TrimSpace(res.Stdout) != "PONG_RESOLVED" {
		t.Fatalf("internal address allowlisted as a literal IP must connect, got %+v", res)
	}
	res = run("localhost", "localhost:"+port)
	if !res.OK || strings.TrimSpace(res.Stdout) != "PONG_RESOLVED" {
		t.Fatalf("allowlisted localhost must connect, got %+v", res)
	}
}
