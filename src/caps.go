package main

import (
	"fmt"
	"strings"
)

// First-class non-forgeable capability tickets (DESIGN.md Pillars 1 & 3):
// OS, Dir, Net, Clock, Rand, Spawn, IO, GPU.

func isCapType(name string) bool {
	switch name {
	case "OS", "Dir", "Net", "Clock", "Rand", "Spawn", "IO", "GPU", "Exec":
		return true
	}
	return false
}

func isCapManagedRC(ty string) bool {
	return ty == "cap:Dir" || ty == "cap:Rand"
}

func capCType(ty string) string {
	switch ty {
	case "cap:OS":
		return "AionCapOS"
	case "cap:Dir":
		return "AionCapDir"
	case "cap:Net":
		return "AionCapNet"
	case "cap:Clock":
		return "AionCapClock"
	case "cap:Rand":
		return "AionCapRand"
	case "cap:Spawn":
		return "AionCapSpawn"
	case "cap:IO":
		return "AionCapIO"
	case "cap:GPU":
		return "AionCapGPU"
	case "cap:Exec":
		return "AionCapExec"
	}
	return "AionCapOS"
}

type capMethodSpec struct {
	nArgs int
	ret   TypeRef
}

func capMethodLookup(capName, method string, sp Span) (capMethodSpec, bool) {
	switch capName {
	case "OS":
		switch method {
		case "dir":
			return capMethodSpec{1, TypeRef{Name: "Dir", Span: sp}}, true
		case "net":
			return capMethodSpec{0, TypeRef{Name: "Net", Span: sp}}, true
		case "clock":
			return capMethodSpec{0, TypeRef{Name: "Clock", Span: sp}}, true
		case "rand":
			return capMethodSpec{0, TypeRef{Name: "Rand", Span: sp}}, true
		case "rand_seeded":
			return capMethodSpec{1, TypeRef{Name: "Rand", Span: sp}}, true
		case "spawn":
			return capMethodSpec{0, TypeRef{Name: "Spawn", Span: sp}}, true
		case "io":
			return capMethodSpec{0, TypeRef{Name: "IO", Span: sp}}, true
		case "gpu":
			return capMethodSpec{0, TypeRef{Name: "GPU", Span: sp}}, true
		case "exec":
			return capMethodSpec{0, TypeRef{Name: "Exec", Span: sp}}, true
		case "env":
			return capMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "has_env":
			return capMethodSpec{1, TypeRef{Name: "bool", Span: sp}}, true
		case "args":
			return capMethodSpec{0, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "temp_dir":
			return capMethodSpec{0, TypeRef{Name: "str", Span: sp}}, true
		case "csprng_bytes":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "trap_shutdown":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "shutdown_requested":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Dir":
		switch method {
		case "read_str":
			return capMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "write_str":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "read_bytes":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "mmap_bytes":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "read_range":
			return capMethodSpec{3, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "write_bytes":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "write_atomic":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "file_size":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "stat_is_dir":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "stat_mtime_ms":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "mkdir_all":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "remove":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "rename":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "open":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "fd_read":
			return capMethodSpec{2, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "fd_write":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "fd_seek":
			return capMethodSpec{3, TypeRef{Name: "i64", Span: sp}}, true
		case "fd_fsync":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "fd_close":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "exists":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "sub":
			return capMethodSpec{1, TypeRef{Name: "Dir", Span: sp}}, true
		case "list":
			return capMethodSpec{0, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "list_dir":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		}
	case "Exec":
		switch method {
		case "run_capture":
			return capMethodSpec{2, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "run_capture_dir":
			return capMethodSpec{3, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "run_capture_in":
			return capMethodSpec{3, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "run_opts":
			return capMethodSpec{6, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "run_dir_opts":
			return capMethodSpec{7, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		}
	case "Net":
		switch method {
		case "listen", "listen_shared":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "listen_addr":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "peer_addr":
			return capMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "shutdown":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "connect":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "connect_timeout":
			return capMethodSpec{3, TypeRef{Name: "i64", Span: sp}}, true
		case "accept_timeout":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "read":
			return capMethodSpec{2, TypeRef{Name: "str", Span: sp}}, true
		case "write":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "read_bytes":
			return capMethodSpec{2, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "write_bytes":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "set_timeout":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "close":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "port":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "lookup_host":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "udp_bind":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "udp_send_to":
			return capMethodSpec{4, TypeRef{Name: "i64", Span: sp}}, true
		case "udp_recv_from":
			return capMethodSpec{3, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "unix_listen":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "unix_connect":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Clock":
		switch method {
		case "now_ms", "wall_ms":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "sleep_ms":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Rand":
		switch method {
		case "next_i64":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "range":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Spawn":
		switch method {
		case "run":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "join":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "IO":
		switch method {
		case "println", "print":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "args_len":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "args_get":
			return capMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		}
	case "GPU":
		switch method {
		case "is_available":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "backend_name":
			return capMethodSpec{0, TypeRef{Name: "str", Span: sp}}, true
		case "set_deterministic":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "sgemm", "sgemm_nt", "sgemm_tn", "bf16_matmul_nt", "matmul_q8_0":
			return capMethodSpec{5, TypeRef{Name: "Slice", DType: "f32", Span: sp}}, true
		case "matvec_q8_0", "matvec_q4_0":
			return capMethodSpec{4, TypeRef{Name: "Slice", DType: "f32", Span: sp}}, true
		case "bf16_to_f32", "f16_to_f32":
			return capMethodSpec{2, TypeRef{Name: "Slice", DType: "f32", Span: sp}}, true
		case "causal_attn_fwd":
			return capMethodSpec{10, TypeRef{Name: "i64", Span: sp}}, true
		case "causal_attn_bwd":
			return capMethodSpec{13, TypeRef{Name: "i64", Span: sp}}, true
		case "adamw_step":
			return capMethodSpec{12, TypeRef{Name: "i64", Span: sp}}, true
		}
	}
	return capMethodSpec{}, false
}

func capTicketForBuiltin(name string) string {
	switch {
	case strings.HasPrefix(name, "file_"), strings.HasPrefix(name, "dir_"):
		return "Dir"
	case strings.HasPrefix(name, "tcp_"), strings.HasPrefix(name, "udp_"), strings.HasPrefix(name, "unix_"), strings.HasPrefix(name, "net_"):
		return "Net"
	case strings.HasPrefix(name, "time_"), strings.HasPrefix(name, "sleep_"):
		return "Clock"
	case strings.HasPrefix(name, "csprng_"):
		return "Rand"
	case strings.HasPrefix(name, "thread_"), strings.HasPrefix(name, "mutex_"), strings.HasPrefix(name, "chan_"):
		return "Spawn"
	case strings.HasPrefix(name, "print_"), strings.HasPrefix(name, "args_"), name == "flush_stdout":
		return "IO"
	}
	return "OS"
}

func (g *cgen) emitCapCall(recvName, capTy, methName string, args []CallArg, sp Span) (string, string) {
	capName := strings.TrimPrefix(capTy, "cap:")
	recvC := g.varRef(recvName)
	argv := func(i int) (string, string) { return g.expr(args[i].Expr) }
	switch capName {
	case "OS":
		switch methName {
		case "dir":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_os_dir(%s, %s)", recvC, p), "cap:Dir"), "cap:Dir"
		case "net":
			return fmt.Sprintf("aion_cap_os_net(%s)", recvC), "cap:Net"
		case "clock":
			return fmt.Sprintf("aion_cap_os_clock(%s)", recvC), "cap:Clock"
		case "rand":
			return g.hoistTemp(fmt.Sprintf("aion_cap_os_rand(%s)", recvC), "cap:Rand"), "cap:Rand"
		case "rand_seeded":
			sc, st := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_os_rand_seeded(%s, %s)", recvC, g.val(sc, st, "i64")), "cap:Rand"), "cap:Rand"
		case "spawn":
			return fmt.Sprintf("aion_cap_os_spawn(%s)", recvC), "cap:Spawn"
		case "io":
			return fmt.Sprintf("aion_cap_os_io(%s)", recvC), "cap:IO"
		case "gpu":
			return fmt.Sprintf("aion_cap_os_gpu(%s)", recvC), "cap:GPU"
		case "exec":
			return fmt.Sprintf("aion_cap_os_exec(%s)", recvC), "cap:Exec"
		case "env":
			k, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_os(%s), aion_env_get(%s))", recvC, k), "str"), "str"
		case "has_env":
			k, _ := argv(0)
			return fmt.Sprintf("(aion_cap_check_os(%s), aion_env_has(%s))", recvC, k), "bool"
		case "args":
			return g.hoistTemp(fmt.Sprintf("aion_cap_os_args(%s)", recvC), "slice:str"), "slice:str"
		case "temp_dir":
			return g.hoistTemp(fmt.Sprintf("aion_cap_os_temp_dir(%s)", recvC), "str"), "str"
		case "csprng_bytes":
			nc, nt := argv(0)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_os(%s), aion_csprng_bytes(%s))", recvC, g.val(nc, nt, "i64")), "slice:u8"), "slice:u8"
		case "trap_shutdown":
			return fmt.Sprintf("(aion_cap_check_os(%s), aion_sig_trap_shutdown())", recvC), "i64"
		case "shutdown_requested":
			return fmt.Sprintf("(aion_cap_check_os(%s), aion_sig_shutdown_requested())", recvC), "i64"
		}
	case "Dir":
		switch methName {
		case "read_str":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_read_str(%s, %s)", recvC, p), "str"), "str"
		case "write_str":
			p, _ := argv(0)
			d, _ := argv(1)
			return fmt.Sprintf("aion_cap_dir_write_str(%s, %s, %s)", recvC, p, d), "i64"
		case "read_bytes":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_read_bytes(%s, %s)", recvC, p), "slice:u8"), "slice:u8"
		case "mmap_bytes":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_mmap_bytes(%s, %s)", recvC, p), "slice:u8"), "slice:u8"
		case "read_range":
			p, _ := argv(0)
			oc, ot := argv(1)
			nc, nt := argv(2)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_read_range(%s, %s, %s, %s)", recvC, p, g.val(oc, ot, "i64"), g.val(nc, nt, "i64")), "slice:u8"), "slice:u8"
		case "write_bytes":
			p, _ := argv(0)
			d, _ := argv(1)
			return fmt.Sprintf("aion_cap_dir_write_bytes(%s, %s, %s)", recvC, p, d), "i64"
		case "write_atomic":
			p, _ := argv(0)
			d, _ := argv(1)
			return fmt.Sprintf("aion_cap_dir_write_atomic(%s, %s, %s)", recvC, p, d), "i64"
		case "file_size":
			p, _ := argv(0)
			return fmt.Sprintf("aion_cap_dir_file_size(%s, %s)", recvC, p), "i64"
		case "stat_is_dir":
			p, _ := argv(0)
			return fmt.Sprintf("aion_cap_dir_stat_is_dir(%s, %s)", recvC, p), "i64"
		case "stat_mtime_ms":
			p, _ := argv(0)
			return fmt.Sprintf("aion_cap_dir_stat_mtime_ms(%s, %s)", recvC, p), "i64"
		case "mkdir_all":
			p, _ := argv(0)
			return fmt.Sprintf("aion_cap_dir_mkdir_all(%s, %s)", recvC, p), "i64"
		case "remove":
			p, _ := argv(0)
			return fmt.Sprintf("aion_cap_dir_remove(%s, %s)", recvC, p), "i64"
		case "rename":
			op, _ := argv(0)
			np, _ := argv(1)
			return fmt.Sprintf("aion_cap_dir_rename(%s, %s, %s)", recvC, op, np), "i64"
		case "open":
			p, _ := argv(0)
			mc, mt := argv(1)
			return fmt.Sprintf("aion_cap_dir_open(%s, %s, %s)", recvC, p, g.val(mc, mt, "i64")), "i64"
		case "fd_read":
			fc, ft := argv(0)
			nc, nt := argv(1)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_fd_read(%s, %s, %s)", recvC, g.val(fc, ft, "i64"), g.val(nc, nt, "i64")), "slice:u8"), "slice:u8"
		case "fd_write":
			fc, ft := argv(0)
			dc, _ := argv(1)
			return fmt.Sprintf("aion_cap_dir_fd_write(%s, %s, %s)", recvC, g.val(fc, ft, "i64"), dc), "i64"
		case "fd_seek":
			fc, ft := argv(0)
			oc, ot := argv(1)
			wc, wt := argv(2)
			return fmt.Sprintf("aion_cap_dir_fd_seek(%s, %s, %s, %s)", recvC, g.val(fc, ft, "i64"), g.val(oc, ot, "i64"), g.val(wc, wt, "i64")), "i64"
		case "fd_fsync":
			fc, ft := argv(0)
			return fmt.Sprintf("aion_cap_dir_fd_fsync(%s, %s)", recvC, g.val(fc, ft, "i64")), "i64"
		case "fd_close":
			fc, ft := argv(0)
			return fmt.Sprintf("aion_cap_dir_fd_close(%s, %s)", recvC, g.val(fc, ft, "i64")), "i64"
		case "exists":
			p, _ := argv(0)
			return fmt.Sprintf("aion_cap_dir_exists(%s, %s)", recvC, p), "i64"
		case "sub":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_sub(%s, %s)", recvC, p), "cap:Dir"), "cap:Dir"
		case "list":
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_list(%s)", recvC), "slice:str"), "slice:str"
		case "list_dir":
			p, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("aion_cap_dir_list_dir(%s, %s)", recvC, p), "slice:str"), "slice:str"
		}
	case "Exec":
		switch methName {
		case "run_capture":
			pc, _ := argv(0)
			ac, _ := argv(1)
			return g.hoistTemp(fmt.Sprintf("aion_cap_exec_run_capture(%s, %s, %s)", recvC, pc, ac), "slice:str"), "slice:str"
		case "run_capture_dir":
			pc, _ := argv(0)
			ac, _ := argv(1)
			dc, _ := argv(2)
			return g.hoistTemp(fmt.Sprintf("aion_cap_exec_run_capture_dir(%s, %s, %s, %s)", recvC, pc, ac, dc), "slice:str"), "slice:str"
		case "run_capture_in":
			pc, _ := argv(0)
			ac, _ := argv(1)
			ic, _ := argv(2)
			return g.hoistTemp(fmt.Sprintf("aion_cap_exec_run_capture_in(%s, %s, %s, %s)", recvC, pc, ac, ic), "slice:str"), "slice:str"
		case "run_opts", "run_dir_opts":
			vals := []string{recvC}
			for i, want := range strings.Fields(capArgs["Exec."+methName]) {
				ac, at := argv(i)
				if want == "bool" || want == "i64" {
					ac = g.val(ac, at, want)
				}
				vals = append(vals, ac)
			}
			return g.hoistTemp(fmt.Sprintf("aion_cap_exec_%s(%s)", methName, strings.Join(vals, ", ")), "slice:str"), "slice:str"
		}
	case "Net":
		switch methName {
		case "listen":
			pc, pt := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_listen(%s))", recvC, g.val(pc, pt, "i64")), "i64"
		case "listen_shared":
			pc, pt := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_listen_shared(%s))", recvC, g.val(pc, pt, "i64")), "i64"
		case "listen_addr":
			hc, _ := argv(0)
			pc, pt := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_listen_addr(%s, %s))", recvC, hc, g.val(pc, pt, "i64")), "i64"
		case "peer_addr":
			fc, ft := argv(0)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_peer_addr(%s))", recvC, g.val(fc, ft, "i64")), "str"), "str"
		case "shutdown":
			fc, ft := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_shutdown(%s))", recvC, g.val(fc, ft, "i64")), "i64"
		case "connect":
			hc, _ := argv(0)
			pc, pt := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_connect(%s, %s))", recvC, hc, g.val(pc, pt, "i64")), "i64"
		case "connect_timeout":
			hc, _ := argv(0)
			pc, pt := argv(1)
			mc, mt := argv(2)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_connect_timeout(%s, %s, %s))", recvC, hc, g.val(pc, pt, "i64"), g.val(mc, mt, "i64")), "i64"
		case "accept_timeout":
			fc, ft := argv(0)
			mc, mt := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_accept_timeout(%s, %s))", recvC, g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "i64"
		case "read":
			fc, ft := argv(0)
			nc, nt := argv(1)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_read(%s, %s))", recvC, g.val(fc, ft, "i64"), g.val(nc, nt, "i64")), "str"), "str"
		case "write":
			fc, ft := argv(0)
			sc, _ := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_write(%s, %s))", recvC, g.val(fc, ft, "i64"), sc), "i64"
		case "read_bytes":
			fc, ft := argv(0)
			nc, nt := argv(1)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_read_bytes(%s, %s))", recvC, g.val(fc, ft, "i64"), g.val(nc, nt, "i64")), "slice:u8"), "slice:u8"
		case "write_bytes":
			fc, ft := argv(0)
			dc, _ := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_write_bytes(%s, %s))", recvC, g.val(fc, ft, "i64"), dc), "i64"
		case "set_timeout":
			fc, ft := argv(0)
			mc, mt := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_set_timeout(%s, %s))", recvC, g.val(fc, ft, "i64"), g.val(mc, mt, "i64")), "i64"
		case "close":
			fc, ft := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_close(%s))", recvC, g.val(fc, ft, "i64")), "i64"
		case "port":
			fc, ft := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_port(%s))", recvC, g.val(fc, ft, "i64")), "i64"
		case "lookup_host":
			hc, _ := argv(0)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_net_lookup_host(%s))", recvC, hc), "slice:str"), "slice:str"
		case "udp_bind":
			pc, pt := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_udp_bind(%s))", recvC, g.val(pc, pt, "i64")), "i64"
		case "udp_send_to":
			fc, ft := argv(0)
			hc, _ := argv(1)
			pc, pt := argv(2)
			dc, _ := argv(3)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_udp_send_to(%s, %s, %s, %s))", recvC, g.val(fc, ft, "i64"), hc, g.val(pc, pt, "i64"), dc), "i64"
		case "udp_recv_from":
			fc, ft := argv(0)
			nc, nt := argv(1)
			mc, mt := argv(2)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_udp_recv_from(%s, %s, %s))", recvC, g.val(fc, ft, "i64"), g.val(nc, nt, "i64"), g.val(mc, mt, "i64")), "slice:str"), "slice:str"
		case "unix_listen":
			dc, _ := argv(0)
			pc, _ := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_unix_listen(%s, %s))", recvC, dc, pc), "i64"
		case "unix_connect":
			dc, _ := argv(0)
			pc, _ := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_unix_connect(%s, %s))", recvC, dc, pc), "i64"
		}
	case "Clock":
		switch methName {
		case "now_ms":
			return fmt.Sprintf("(aion_cap_check_clock(%s), aion_time_ms())", recvC), "i64"
		case "wall_ms":
			return fmt.Sprintf("(aion_cap_check_clock(%s), aion_wall_ms())", recvC), "i64"
		case "sleep_ms":
			mc, mt := argv(0)
			return fmt.Sprintf("(aion_cap_check_clock(%s), aion_sleep_ms(%s))", recvC, g.val(mc, mt, "i64")), "i64"
		}
	case "Rand":
		switch methName {
		case "next_i64":
			return fmt.Sprintf("aion_cap_rand_next(%s)", recvC), "i64"
		case "range":
			lc, lt := argv(0)
			hc, ht := argv(1)
			return fmt.Sprintf("aion_cap_rand_range(%s, %s, %s)", recvC, g.val(lc, lt, "i64"), g.val(hc, ht, "i64")), "i64"
		}
	case "Spawn":
		switch methName {
		case "run":
			fc, ft := argv(0)
			g.tempSeq++
			tmp := fmt.Sprintf("_thr_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "aion_cap_check_spawn(%s);\n%s %s = %s;\nif (%s.fn == NULL) %s;\n", recvC, cType(ft), tmp, fc, tmp, formatCheckFailC(CheckNilFunc))
			return fmt.Sprintf("aion_thread_spawn(%s.fn, %s.env, %s.inc, %s.dec)", tmp, tmp, tmp, tmp), "i64"
		case "join":
			hc, ht := argv(0)
			return fmt.Sprintf("(aion_cap_check_spawn(%s), aion_thread_join(%s))", recvC, g.val(hc, ht, "i64")), "i64"
		}
	case "IO":
		switch methName {
		case "println":
			sc, _ := argv(0)
			return fmt.Sprintf("(aion_cap_check_io(%s), aion_cap_io_println(%s))", recvC, sc), "i64"
		case "print":
			sc, _ := argv(0)
			return fmt.Sprintf("(aion_cap_check_io(%s), aion_print_s(%s))", recvC, sc), "i64"
		case "args_len":
			return fmt.Sprintf("(aion_cap_check_io(%s), aion_args_len())", recvC), "i64"
		case "args_get":
			ic, it := argv(0)
			return fmt.Sprintf("(aion_cap_check_io(%s), aion_str_lit(aion_args_get(%s)))", recvC, g.val(ic, it, "i64")), "str"
		}
	case "GPU":
		switch methName {
		case "is_available":
			return fmt.Sprintf("aion_cap_gpu_is_available(%s)", recvC), "i64"
		case "backend_name":
			return fmt.Sprintf("aion_cap_gpu_backend_name(%s)", recvC), "str"
		case "set_deterministic":
			vc, vt := argv(0)
			return fmt.Sprintf("aion_cap_gpu_set_deterministic(%s, %s)", recvC, g.val(vc, vt, "i64")), "i64"
		case "sgemm", "sgemm_nt", "sgemm_tn", "bf16_matmul_nt", "matmul_q8_0":
			mc, mt := argv(0)
			nc, nt := argv(1)
			kc, kt := argv(2)
			ac, _ := argv(3)
			bc, _ := argv(4)
			return g.hoistTemp(fmt.Sprintf("aion_cap_gpu_%s(%s, %s, %s, %s, %s, %s)", methName, recvC, g.val(mc, mt, "i64"), g.val(nc, nt, "i64"), g.val(kc, kt, "i64"), ac, bc), "slice:f32"), "slice:f32"
		case "matvec_q8_0", "matvec_q4_0":
			rc, rt := argv(0)
			cc, ct := argv(1)
			xc, _ := argv(2)
			qc, _ := argv(3)
			return g.hoistTemp(fmt.Sprintf("aion_cap_gpu_%s(%s, %s, %s, %s, %s)", methName, recvC, g.val(rc, rt, "i64"), g.val(cc, ct, "i64"), xc, qc), "slice:f32"), "slice:f32"
		case "bf16_to_f32", "f16_to_f32":
			rc, _ := argv(0)
			nc, nt := argv(1)
			return g.hoistTemp(fmt.Sprintf("aion_cap_gpu_%s(%s, %s, %s)", methName, recvC, rc, g.val(nc, nt, "i64")), "slice:f32"), "slice:f32"
		case "causal_attn_fwd":
			qc, _ := argv(0)
			kc, _ := argv(1)
			vc, _ := argv(2)
			pc, _ := argv(3)
			oc, _ := argv(4)
			bc, bt := argv(5)
			tc, tt := argv(6)
			hc, ht := argv(7)
			kvhc, kvht := argv(8)
			hdc, hdt := argv(9)
			return fmt.Sprintf("aion_cap_gpu_causal_attn_fwd(%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)",
				recvC, qc, kc, vc, pc, oc,
				g.val(bc, bt, "i64"), g.val(tc, tt, "i64"), g.val(hc, ht, "i64"), g.val(kvhc, kvht, "i64"), g.val(hdc, hdt, "i64")), "i64"
		case "causal_attn_bwd":
			doc, _ := argv(0)
			qc, _ := argv(1)
			kc, _ := argv(2)
			vc, _ := argv(3)
			pc, _ := argv(4)
			dqc, _ := argv(5)
			dkc, _ := argv(6)
			dvc, _ := argv(7)
			bc, bt := argv(8)
			tc, tt := argv(9)
			hc, ht := argv(10)
			kvhc, kvht := argv(11)
			hdc, hdt := argv(12)
			return fmt.Sprintf("aion_cap_gpu_causal_attn_bwd(%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)",
				recvC, doc, qc, kc, vc, pc, dqc, dkc, dvc,
				g.val(bc, bt, "i64"), g.val(tc, tt, "i64"), g.val(hc, ht, "i64"), g.val(kvhc, kvht, "i64"), g.val(hdc, hdt, "i64")), "i64"
		case "adamw_step":
			wc, _ := argv(0)
			mc, _ := argv(1)
			vc, _ := argv(2)
			gc, _ := argv(3)
			lrc, lrt := argv(4)
			wdc, wdt := argv(5)
			b1c, b1t := argv(6)
			b2c, b2t := argv(7)
			epc, ept := argv(8)
			bc1c, bc1t := argv(9)
			bc2c, bc2t := argv(10)
			csc, cst := argv(11)
			return fmt.Sprintf("aion_cap_gpu_adamw_step(%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)",
				recvC, wc, mc, vc, gc,
				g.val(lrc, lrt, "f32"), g.val(wdc, wdt, "f32"), g.val(b1c, b1t, "f32"), g.val(b2c, b2t, "f32"),
				g.val(epc, ept, "f32"), g.val(bc1c, bc1t, "f32"), g.val(bc2c, bc2t, "f32"), g.val(csc, cst, "f32")), "i64"
		}
	}
	g.fail(sp, "unknown capability method %s.%s", capName, methName)
	return "0LL", "i64"
}

const aionCCapsRuntime = `
// First-class non-forgeable capability tickets (DESIGN.md Pillars 1 & 3)
typedef struct { int64_t _token; } AionCapOS;
typedef struct AionCapDirBody {
    AionStr root;
    int32_t readonly;
    int32_t root_fd; // pinned O_RDONLY|O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC (-1 when unpinned outside sandbox or in sim mode)
    uint64_t dir_id; // unique capability instance identity for Dir-bound fd handles
    // d.sub() of a folder that did not exist yet: resolved from anchor by sub_rel on each use,
    // walking every component with O_NOFOLLOW, never by the root path.
    struct AionCapDirBody* anchor;
    AionStr sub_rel;
} AionCapDirBody;
typedef AionCapDirBody* AionCapDir;
typedef struct { int64_t _token; } AionCapNet;
typedef struct { int64_t _token; } AionCapClock;
typedef struct { uint64_t state; } AionCapRandBody;
typedef AionCapRandBody* AionCapRand;
typedef struct { int64_t _token; } AionCapSpawn;
typedef struct { int64_t _token; } AionCapIO;
typedef struct { int64_t _token; } AionCapExec;

static uint64_t aion_dir_id_seq = 0;

static inline void aion_cap_check_token(int64_t tok, const char* name) {
    if (tok != 1) aion_fail(name);
}

static inline void aion_cap_check_os(AionCapOS o) {
    aion_cap_check_token(o._token, "capability violation: uninitialized OS ticket");
}
static inline void aion_cap_check_net(AionCapNet n) {
    aion_cap_check_token(n._token, "capability violation: uninitialized Net ticket");
}
static inline void aion_cap_check_clock(AionCapClock c) {
    aion_cap_check_token(c._token, "capability violation: uninitialized Clock ticket");
}
static inline void aion_cap_check_spawn(AionCapSpawn s) {
    aion_cap_check_token(s._token, "capability violation: uninitialized Spawn ticket");
}
static inline void aion_cap_check_io(AionCapIO io) {
    aion_cap_check_token(io._token, "capability violation: uninitialized IO ticket");
}

static inline void aion_cap_dir_check(AionCapDir d) {
    if (d == NULL || d->dir_id == 0) {
        aion_fail("capability violation: uninitialized Dir ticket");
    }
}

static inline AionCapDir aion_cap_dir_alloc(AionStr root_owned, int32_t readonly, int root_fd) {
    AionCapDir d = (AionCapDir)aion_rc_alloc((int64_t)sizeof(AionCapDirBody));
    d->root = root_owned;
    d->readonly = readonly;
    d->root_fd = root_fd;
    d->dir_id = __atomic_add_fetch(&aion_dir_id_seq, 1ULL, __ATOMIC_RELAXED);
    d->anchor = NULL;
    d->sub_rel = aion_str_lit("");
    return d;
}

static inline void aion_cap_dir_inc(AionCapDir d) {
    if (d != NULL) aion_rc_inc(d);
}
#ifndef AION_SIM_MODE
static void aion_dir_fd_drop_all(uint64_t dir_id);
#endif
static inline void aion_cap_dir_dec(AionCapDir d) {
    if (d != NULL && aion_rc_dec_check(d)) {
        aion_str_dec(d->root);
#ifndef AION_SIM_MODE
        aion_dir_fd_drop_all(d->dir_id);
        if (d->root_fd >= 0) close(d->root_fd);
#endif
        if (d->anchor != NULL) {
            aion_str_dec(d->sub_rel);
            aion_cap_dir_dec(d->anchor);
        }
        aion_rc_free_header(d);
    }
}

static inline void aion_cap_rand_inc(AionCapRand r) { if (r != NULL) aion_rc_inc(r); }
static inline void aion_cap_rand_dec(AionCapRand r) {
    if (r != NULL && aion_rc_dec_check(r)) {
        aion_rc_free_header(r);
    }
}

static AionCapDir aion_cap_dir_sub(AionCapDir d, AionStr rel);

static inline AionCapDir aion_cap_os_dir(AionCapOS os, AionStr root) {
    aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket");
#ifdef AION_SANDBOX_DIR_ROOT
#ifndef AION_SIM_MODE
    int rfd = open(AION_SANDBOX_DIR_ROOT, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (rfd < 0) {
        aion_fail("capability violation: sandbox Dir root inaccessible");
    }
#else
    int rfd = -1;
#endif
    AionCapDir base = aion_cap_dir_alloc(aion_str_lit(AION_SANDBOX_DIR_ROOT), AION_SANDBOX_DIR_RO, rfd);
    if (root.len == 0 || (root.len == 1 && root.data[0] == '.')) {
        return base;
    }
    AionCapDir sub = aion_cap_dir_sub(base, root);
    aion_cap_dir_dec(base);
    return sub;
#elif defined(AION_SANDBOX_MODE)
    (void)root;
    aion_fail("sandbox violation: Dir capability not granted");
    return NULL;
#else
#ifndef AION_SIM_MODE
    int rfd = -1;
    if (root.data != NULL && root.len > 0) {
        rfd = open(root.data, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
        if (rfd < 0 && (errno == ELOOP || errno == ENOTDIR)) {
            aion_fail("capability violation: symlink escapes Dir root");
        }
    }
#else
    int rfd = -1;
#endif
    aion_str_inc(root);
    return aion_cap_dir_alloc(root, 0, rfd);
#endif
}
static inline AionCapNet   aion_cap_os_net(AionCapOS os)   { aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket"); return (AionCapNet){1}; }
static inline AionCapClock aion_cap_os_clock(AionCapOS os) { aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket"); return (AionCapClock){1}; }
static inline AionCapSpawn aion_cap_os_spawn(AionCapOS os) { aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket"); return (AionCapSpawn){1}; }
static inline AionCapIO    aion_cap_os_io(AionCapOS os)    { aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket"); return (AionCapIO){1}; }
static inline AionCapExec  aion_cap_os_exec(AionCapOS os)  { aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket"); return (AionCapExec){1}; }

static AionSliceStr aion_cap_os_args(AionCapOS os) {
    aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket");
    int64_t n = aion_args_len();
    AionSliceStr out = AionSliceStr_new(0);
    for (int64_t i = 0; i < n; i++) {
        AionStr s = aion_str_lit(aion_args_get(i));
        AionSliceStr_push(out, s);
    }
    return out;
}

static AionStr aion_cap_os_temp_dir(AionCapOS os) {
    aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket");
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_ALLOW_ENV)
    aion_fail("sandbox violation: env capability denied");
#endif
    const char* td = getenv("TMPDIR");
    if (td == NULL || td[0] == '\0') td = "/tmp";
    int64_t n = (int64_t)strlen(td);
    while (n > 1 && td[n - 1] == '/') n--;
    AionStr out = aion_str_alloc(n);
    memcpy((char*)out.data, td, (size_t)n);
    return out;
}

static inline AionCapRand aion_cap_os_rand_seeded(AionCapOS os, int64_t seed) {
    aion_cap_check_token(os._token, "capability violation: uninitialized OS ticket");
    AionCapRand r = (AionCapRand)aion_rc_alloc((int64_t)sizeof(AionCapRandBody));
    uint64_t s = (uint64_t)seed;
    if (s == 0) s = 0x9e3779b97f4a7c15ULL;
    r->state = s;
    return r;
}

#ifndef AION_SIM_MODE
static inline AionCapRand aion_cap_os_rand(AionCapOS os) {
    return aion_cap_os_rand_seeded(os, aion_time_ms() ^ 0x517cc1b727220a95LL);
}
#endif // !AION_SIM_MODE

static inline int64_t aion_cap_rand_next(AionCapRand r) {
    if (r == NULL) aion_fail("nil Rand capability");
    // Deterministic SplitMix64 step
    uint64_t z = (r->state += 0x9e3779b97f4a7c15ULL);
    z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9ULL;
    z = (z ^ (z >> 27)) * 0x94d049bb133111ebULL;
    z = z ^ (z >> 31);
    return (int64_t)(z & 0x7fffffffffffffffULL);
}

static inline int64_t aion_cap_rand_range(AionCapRand r, int64_t lo, int64_t hi) {
    if (hi <= lo) aion_fail("Rand.range requires hi > lo");
    // Unsigned throughout: hi - lo may exceed INT64_MAX, and then 63 random bits are too few.
    uint64_t span = (uint64_t)hi - (uint64_t)lo;
    uint64_t v = (uint64_t)aion_cap_rand_next(r);
    if (span > (uint64_t)INT64_MAX) v = (v << 1) | ((uint64_t)aion_cap_rand_next(r) & 1);
    return (int64_t)((uint64_t)lo + v % span);
}

#include <errno.h>

static void aion_cap_dir_validate_rel(AionStr rel) {
    if (rel.len <= 0) aion_fail("capability violation: empty relative path");
    if (rel.data[0] == '/' || rel.data[0] == '\\') {
        aion_fail("capability violation: absolute path escapes Dir root");
    }
    for (int64_t i = 0; i < rel.len; i++) {
        if (rel.data[i] == '\0') aion_fail("capability violation: NUL byte in path");
        if (rel.data[i] == '\\') aion_fail("capability violation: backslash in relative path");
        if (rel.data[i] == '.' && i + 1 < rel.len && rel.data[i + 1] == '.') {
            int left_ok = (i == 0 || rel.data[i - 1] == '/');
            int right_ok = (i + 2 == rel.len || rel.data[i + 2] == '/');
            if (left_ok && right_ok) {
                aion_fail("capability violation: '..' path escapes Dir root");
            }
        }
    }
}

static AionStr aion_cap_dir_join_safe(AionCapDir d, AionStr rel) {
    aion_cap_dir_check(d);
    aion_cap_dir_validate_rel(rel);
    AionStr slash = aion_str_lit("/");
    AionStr p1 = aion_str_concat(d->root, slash);
    AionStr full = aion_str_concat(p1, rel);
    aion_str_dec(p1);
    return full;
}

#ifndef AION_SIM_MODE
// Open each component of rel below dir fd cur as a directory, never following a symlink.
// Consumes cur; returns the last directory's fd, or -1 if one is missing.
static int aion_cap_dir_walk_dirs(int cur, AionStr rel) {
    int64_t pos = 0;
    while (pos < rel.len) {
        while (pos < rel.len && rel.data[pos] == '/') pos++;
        int64_t start = pos;
        while (pos < rel.len && rel.data[pos] != '/') pos++;
        int64_t clen = pos - start;
        if (clen == 0 || (clen == 1 && rel.data[start] == '.')) continue;
        char comp[1024];
        if ((size_t)clen + 1 > sizeof(comp)) { close(cur); aion_fail("capability violation: path component too long"); }
        memcpy(comp, rel.data + start, (size_t)clen);
        comp[clen] = '\0';
        int next_fd = openat(cur, comp, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
        int saved = errno;
        close(cur);
        if (next_fd < 0) {
            if (saved == ELOOP || saved == ENOTDIR) aion_fail("capability violation: symlink escapes Dir root");
            return -1;
        }
        cur = next_fd;
    }
    return cur;
}

static int aion_cap_dir_open_root(AionCapDir d) {
    aion_cap_dir_check(d);
    if (d->root_fd >= 0) {
        return fcntl(d->root_fd, F_DUPFD_CLOEXEC, 0);
    }
    if (d->anchor != NULL) {
        int cur = aion_cap_dir_open_root(d->anchor);
        return cur < 0 ? -1 : aion_cap_dir_walk_dirs(cur, d->sub_rel);
    }
#ifdef AION_SANDBOX_MODE
    return -1;
#else
    // Only an os.dir() root reaches here: its path is the grant itself.
    int fd = open(d->root.data, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (fd < 0 && (errno == ELOOP || errno == ENOTDIR)) {
        aion_fail("capability violation: symlink escapes Dir root");
    }
    return fd;
#endif
}

// Generational Dir-bound file descriptor handle table (prevents raw OS fd forgery,
// cross-Dir fd theft, use-after-close, and writes on read-only handles).
typedef struct {
    int os_fd;
    uint32_t gen;
    uint64_t dir_id;
    int32_t writable;
    int32_t in_use;
    int32_t closing; // closed by the program; the OS fd stays open until refs drops to 0
    uint32_t refs;   // calls currently using os_fd
} AionDirFdSlot;

#define AION_MAX_DIR_FDS 1024
static AionDirFdSlot aion_dir_fd_tab[AION_MAX_DIR_FDS];
static pthread_mutex_t aion_dir_fd_mu = PTHREAD_MUTEX_INITIALIZER;
static int64_t aion_dir_fd_live = 0; // slots in use, so dropping a Dir can skip the scan

static int64_t aion_dir_fd_alloc(uint64_t dir_id, int os_fd, int32_t writable) {
    pthread_mutex_lock(&aion_dir_fd_mu);
    for (int i = 0; i < AION_MAX_DIR_FDS; i++) {
        if (!aion_dir_fd_tab[i].in_use) {
            uint32_t g = (aion_dir_fd_tab[i].gen + 1U) & 0x7FFFFFFFU;
            if (g == 0U) g = 1U;
            aion_dir_fd_tab[i].gen = g;
            aion_dir_fd_tab[i].os_fd = os_fd;
            aion_dir_fd_tab[i].dir_id = dir_id;
            aion_dir_fd_tab[i].writable = writable;
            aion_dir_fd_tab[i].in_use = 1;
            aion_dir_fd_tab[i].closing = 0;
            aion_dir_fd_tab[i].refs = 0;
            aion_dir_fd_live++;
            pthread_mutex_unlock(&aion_dir_fd_mu);
            return ((int64_t)g << 20) | (int64_t)(i + 1);
        }
    }
    pthread_mutex_unlock(&aion_dir_fd_mu);
    return -1;
}

// Frees a slot whose last user is gone; the caller holds the lock and closes the fd it returns.
static int aion_dir_fd_free_locked(AionDirFdSlot* s) {
    int os_fd = s->os_fd;
    s->in_use = 0;
    s->closing = 0;
    s->os_fd = -1;
    s->dir_id = 0;
    s->writable = 0;
    aion_dir_fd_live--;
    return os_fd;
}

// Locks the table and returns the live slot of d named by handle, or traps.
static AionDirFdSlot* aion_dir_fd_slot_locked(AionCapDir d, int64_t handle) {
    aion_cap_dir_check(d);
    int64_t slot_num = (handle & 0xFFFFFLL) - 1;
    uint32_t gen = (uint32_t)((uint64_t)handle >> 20);
    if (handle <= 0 || slot_num < 0 || slot_num >= AION_MAX_DIR_FDS || gen == 0U) {
        aion_fail("capability violation: invalid, closed, or foreign Dir file handle");
    }
    pthread_mutex_lock(&aion_dir_fd_mu);
    AionDirFdSlot* s = &aion_dir_fd_tab[slot_num];
    if (!s->in_use || s->closing || s->gen != gen || s->dir_id != d->dir_id) {
        pthread_mutex_unlock(&aion_dir_fd_mu);
        aion_fail("capability violation: invalid, closed, or foreign Dir file handle");
    }
    return s;
}

// Pins the handle's OS fd for one call; every aion_dir_fd_get needs one aion_dir_fd_put.
static int aion_dir_fd_get(AionCapDir d, int64_t handle, int need_write, AionDirFdSlot** slot_out) {
    AionDirFdSlot* s = aion_dir_fd_slot_locked(d, handle);
    if (need_write && (d->readonly || !s->writable)) {
        pthread_mutex_unlock(&aion_dir_fd_mu);
        aion_fail("sandbox violation: write on read-only Dir handle");
    }
    s->refs++;
    int os_fd = s->os_fd;
    pthread_mutex_unlock(&aion_dir_fd_mu);
    *slot_out = s;
    return os_fd;
}

static void aion_dir_fd_put(AionDirFdSlot* s) {
    pthread_mutex_lock(&aion_dir_fd_mu);
    int os_fd = -1;
    if (s->refs > 0 && --s->refs == 0 && s->closing) os_fd = aion_dir_fd_free_locked(s);
    pthread_mutex_unlock(&aion_dir_fd_mu);
    if (os_fd >= 0) close(os_fd);
}

// A handle closed while in use is closed by its last user, so its fd number is not reused early.
static int64_t aion_dir_fd_release(AionCapDir d, int64_t handle) {
    AionDirFdSlot* s = aion_dir_fd_slot_locked(d, handle);
    if (s->refs > 0) {
        s->closing = 1;
        pthread_mutex_unlock(&aion_dir_fd_mu);
        return 0;
    }
    int os_fd = aion_dir_fd_free_locked(s);
    pthread_mutex_unlock(&aion_dir_fd_mu);
    return close(os_fd) == 0 ? 0 : -1;
}

// Closes every handle still open on a Dir that is being dropped.
static void aion_dir_fd_drop_all(uint64_t dir_id) {
    pthread_mutex_lock(&aion_dir_fd_mu);
    for (int i = 0; i < AION_MAX_DIR_FDS && aion_dir_fd_live > 0; i++) {
        AionDirFdSlot* s = &aion_dir_fd_tab[i];
        if (!s->in_use || s->closing || s->dir_id != dir_id) continue;
        if (s->refs > 0) {
            s->closing = 1;
        } else {
            close(aion_dir_fd_free_locked(s));
        }
    }
    pthread_mutex_unlock(&aion_dir_fd_mu);
}

// Walk all intermediate components under d.root using openat(..., O_DIRECTORY | O_NOFOLLOW)
// and return an open fd to the parent directory plus the final leaf component name.
// Returns -1 if an intermediate directory does not exist (and never follows symlinks).
static int aion_cap_dir_open_parent(AionCapDir d, AionStr rel, char* leaf_out, size_t leaf_cap) {
    aion_cap_dir_validate_rel(rel);
    int cur = aion_cap_dir_open_root(d);
    if (cur < 0) return -1;
    int64_t pos = 0;
    while (pos < rel.len && rel.data[pos] == '/') pos++;
    while (pos < rel.len) {
        int64_t start = pos;
        while (pos < rel.len && rel.data[pos] != '/') pos++;
        int64_t clen = pos - start;
        int64_t next_pos = pos;
        while (next_pos < rel.len && rel.data[next_pos] == '/') next_pos++;
        int is_last = (next_pos >= rel.len);
        if (clen == 1 && rel.data[start] == '.') {
            if (is_last) {
                if (leaf_cap < 2) { close(cur); aion_fail("capability violation: path too long"); }
                leaf_out[0] = '.';
                leaf_out[1] = '\0';
                return cur;
            }
            pos = next_pos;
            continue;
        }
        if ((size_t)clen + 1 > leaf_cap) {
            close(cur);
            aion_fail("capability violation: path component too long");
        }
        char comp[1024];
        if ((size_t)clen + 1 > sizeof(comp)) {
            close(cur);
            aion_fail("capability violation: path component too long");
        }
        memcpy(comp, rel.data + start, (size_t)clen);
        comp[clen] = '\0';
        if (is_last) {
            memcpy(leaf_out, comp, (size_t)clen + 1);
            return cur;
        }
        int next_fd = openat(cur, comp, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
        int saved = errno;
        close(cur);
        if (next_fd < 0) {
            if (saved == ELOOP || saved == ENOTDIR) {
                aion_fail("capability violation: symlink escapes Dir root");
            }
            return -1;
        }
        cur = next_fd;
        pos = next_pos;
    }
    close(cur);
    aion_fail("capability violation: empty relative path");
    return -1;
}

static AionStr aion_cap_dir_read_str(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return aion_str_lit("");
    int fd = openat(pfd, leaf, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return aion_str_lit("");
    }
    struct stat st;
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= 0) {
        close(fd);
        return aion_str_lit("");
    }
    int64_t sz = (int64_t)st.st_size;
    AionStr out = aion_str_alloc(sz);
    int64_t off = 0;
    while (off < sz) {
        ssize_t n = read(fd, (char*)out.data + off, (size_t)(sz - off));
        if (n <= 0) break;
        off += (int64_t)n;
    }
    ((char*)out.data)[off] = '\0';
    out.len = off;
    close(fd);
    return out;
}

static int64_t aion_cap_dir_write_str(AionCapDir d, AionStr rel, AionStr data) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    int fd = openat(pfd, leaf, O_WRONLY | O_CREAT | O_TRUNC | O_NOFOLLOW | O_CLOEXEC, 0644);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return -1;
    }
    int64_t off = 0;
    while (off < data.len) {
        ssize_t n = write(fd, data.data + off, (size_t)(data.len - off));
        if (n <= 0) { close(fd); return -1; }
        off += (int64_t)n;
    }
    if (close(fd) != 0) return -1;
    return 0;
}

static int64_t aion_cap_dir_exists(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return 0;
    struct stat st;
    int rc = fstatat(pfd, leaf, &st, AT_SYMLINK_NOFOLLOW);
    close(pfd);
    if (rc != 0) return 0;
    if (S_ISLNK(st.st_mode)) aion_fail("capability violation: symlink escapes Dir root");
    return 1;
}

static AionCapDir aion_cap_dir_sub(AionCapDir d, AionStr rel) {
    aion_cap_dir_check(d);
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    int sfd = -1;
    if (pfd >= 0) {
        sfd = openat(pfd, leaf, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
        int saved = errno;
        close(pfd);
        if (sfd < 0 && (saved == ELOOP || saved == ENOTDIR)) {
            aion_fail("capability violation: symlink escapes Dir root");
        }
    }
    AionStr full = aion_cap_dir_join_safe(d, rel);
    AionCapDir sub = aion_cap_dir_alloc(full, d->readonly, sfd);
    if (sfd < 0) {
        // Missing folder: remember (pinned ancestor, relative path), never the path string.
        AionCapDir anchor = d->anchor != NULL ? d->anchor : d;
        AionStr srel = rel;
        aion_str_inc(srel);
        if (d->anchor != NULL) {
            AionStr p1 = aion_str_concat(d->sub_rel, aion_str_lit("/"));
            aion_str_dec(srel);
            srel = aion_str_concat(p1, rel);
            aion_str_dec(p1);
        }
        aion_cap_dir_inc(anchor);
        sub->anchor = anchor;
        sub->sub_rel = srel;
    }
    return sub;
}

static AionSliceStr aion_cap_dir_list_fd(int dirfd) {
    AionSliceStr out = AionSliceStr_new(0);
    if (dirfd < 0) return out;
    DIR* dp = fdopendir(dirfd);
    if (!dp) { close(dirfd); return out; }
    struct dirent* ent;
    while ((ent = readdir(dp)) != NULL) {
        if (strcmp(ent->d_name, ".") == 0 || strcmp(ent->d_name, "..") == 0) continue;
        int64_t n = (int64_t)strlen(ent->d_name);
        AionStr s = aion_str_alloc(n);
        memcpy((char*)s.data, ent->d_name, (size_t)n);
        AionSliceStr_push(out, s);
        aion_str_dec(s);
    }
    closedir(dp);
    for (int64_t i = 0; i < out->len; i++) {
        for (int64_t j = i + 1; j < out->len; j++) {
            if (aion_str_cmp(out->data[j], out->data[i]) < 0) {
                AionStr tmp = out->data[i];
                out->data[i] = out->data[j];
                out->data[j] = tmp;
            }
        }
    }
    return out;
}

static AionSliceStr aion_cap_dir_list(AionCapDir d) {
    int fd = aion_cap_dir_open_root(d);
    return aion_cap_dir_list_fd(fd);
}

static AionSliceStr aion_cap_dir_list_dir(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return AionSliceStr_new(0);
    int sfd = openat(pfd, leaf, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    int saved = errno;
    close(pfd);
    if (sfd < 0) {
        if (saved == ELOOP || saved == ENOTDIR) {
            aion_fail("capability violation: symlink escapes Dir root");
        }
        return AionSliceStr_new(0);
    }
    return aion_cap_dir_list_fd(sfd);
}

static AionSliceU8 aion_cap_dir_read_bytes(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return AionSliceU8_new(0);
    int fd = openat(pfd, leaf, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return AionSliceU8_new(0);
    }
    struct stat st;
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= 0) {
        close(fd);
        return AionSliceU8_new(0);
    }
    int64_t sz = (int64_t)st.st_size;
    AionSliceU8 out = AionSliceU8_new(sz);
    int64_t off = 0;
    while (off < sz) {
        ssize_t n = read(fd, out->data + off, (size_t)(sz - off));
        if (n <= 0) break;
        off += (int64_t)n;
    }
    out->len = off;
    close(fd);
    return out;
}

// Zero-copy POSIX mmap read-only slice backed by OS virtual memory (auto-munmap on RC==0, CoW-safe).
static AionSliceU8 aion_cap_dir_mmap_bytes(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return AionSliceU8_new(0);
    int fd = openat(pfd, leaf, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return AionSliceU8_new(0);
    }
    struct stat st;
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= 0) {
        close(fd);
        return AionSliceU8_new(0);
    }
    int64_t sz = (int64_t)st.st_size;
    aion_mem_track_add(sz);
    void* ptr = mmap(NULL, (size_t)sz, PROT_READ, MAP_PRIVATE, fd, 0);
    close(fd);
    if (ptr == MAP_FAILED) {
        aion_mem_track_sub(sz);
        return aion_cap_dir_read_bytes(d, rel);
    }
    AionSliceU8 out = (AionSliceU8)aion_rc_alloc((int64_t)sizeof(AionSliceU8Body));
    out->len = sz;
    out->cap = -sz; // Negative cap marks read-only mmap backing (munmap on dec, CoW on mut)
    out->data = (uint8_t*)ptr;
    return out;
}

static AionSliceU8 aion_cap_dir_read_range(AionCapDir d, AionStr rel, int64_t offset, int64_t count) {
    if (offset < 0 || count <= 0) return AionSliceU8_new(0);
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return AionSliceU8_new(0);
    int fd = openat(pfd, leaf, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return AionSliceU8_new(0);
    }
    AionSliceU8 out = AionSliceU8_new(count);
    int64_t got = 0;
    while (got < count) {
        ssize_t n = pread(fd, out->data + got, (size_t)(count - got), (off_t)(offset + got));
        if (n <= 0) break;
        got += (int64_t)n;
    }
    out->len = got;
    close(fd);
    return out;
}

static int64_t aion_cap_dir_write_bytes(AionCapDir d, AionStr rel, AionSliceU8 data) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    if (data == NULL) return -1;
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    int fd = openat(pfd, leaf, O_WRONLY | O_CREAT | O_TRUNC | O_NOFOLLOW | O_CLOEXEC, 0644);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return -1;
    }
    int64_t off = 0;
    while (off < data->len) {
        ssize_t n = write(fd, data->data + off, (size_t)(data->len - off));
        if (n <= 0) { close(fd); return -1; }
        off += (int64_t)n;
    }
    if (close(fd) != 0) return -1;
    return 0;
}

static int64_t aion_cap_dir_file_size(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    struct stat st;
    int rc = fstatat(pfd, leaf, &st, AT_SYMLINK_NOFOLLOW);
    close(pfd);
    if (rc != 0) return -1;
    if (S_ISLNK(st.st_mode)) aion_fail("capability violation: symlink escapes Dir root");
    return (int64_t)st.st_size;
}

static int64_t aion_cap_dir_stat_is_dir(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    struct stat st;
    int rc = fstatat(pfd, leaf, &st, AT_SYMLINK_NOFOLLOW);
    close(pfd);
    if (rc != 0) return -1;
    if (S_ISLNK(st.st_mode)) aion_fail("capability violation: symlink escapes Dir root");
    return S_ISDIR(st.st_mode) ? 1 : 0;
}

static int64_t aion_cap_dir_stat_mtime_ms(AionCapDir d, AionStr rel) {
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    struct stat st;
    int rc = fstatat(pfd, leaf, &st, AT_SYMLINK_NOFOLLOW);
    close(pfd);
    if (rc != 0) return -1;
    if (S_ISLNK(st.st_mode)) aion_fail("capability violation: symlink escapes Dir root");
#ifdef __APPLE__
    return (int64_t)st.st_mtimespec.tv_sec * 1000LL + (int64_t)(st.st_mtimespec.tv_nsec / 1000000LL);
#else
    return (int64_t)st.st_mtim.tv_sec * 1000LL + (int64_t)(st.st_mtim.tv_nsec / 1000000LL);
#endif
}

static int64_t aion_cap_dir_mkdir_all(AionCapDir d, AionStr rel) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    aion_cap_dir_validate_rel(rel);
    int cur = aion_cap_dir_open_root(d);
    if (cur < 0 && d->anchor != NULL) {
        AionStr p1 = aion_str_concat(d->sub_rel, aion_str_lit("/"));
        AionStr full = aion_str_concat(p1, rel);
        aion_str_dec(p1);
        int64_t rc = aion_cap_dir_mkdir_all(d->anchor, full);
        aion_str_dec(full);
        return rc;
    }
    if (cur < 0) {
#ifdef AION_SANDBOX_MODE
        return -1;
#else
        // Ensure root itself exists if not yet created (non-sandboxed os.dir("/tmp/..."))
        if (mkdir(d->root.data, 0755) != 0 && errno != EEXIST) return -1;
        cur = aion_cap_dir_open_root(d);
        if (cur < 0) return -1;
#endif
    }
    int64_t pos = 0;
    while (pos < rel.len && rel.data[pos] == '/') pos++;
    while (pos < rel.len) {
        int64_t start = pos;
        while (pos < rel.len && rel.data[pos] != '/') pos++;
        int64_t clen = pos - start;
        while (pos < rel.len && rel.data[pos] == '/') pos++;
        if (clen == 1 && rel.data[start] == '.') continue;
        char comp[1024];
        if ((size_t)clen + 1 > sizeof(comp)) { close(cur); aion_fail("capability violation: path component too long"); }
        memcpy(comp, rel.data + start, (size_t)clen);
        comp[clen] = '\0';
        if (mkdirat(cur, comp, 0755) != 0 && errno != EEXIST) {
            close(cur);
            return -1;
        }
        int next_fd = openat(cur, comp, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
        int saved = errno;
        close(cur);
        if (next_fd < 0) {
            if (saved == ELOOP || saved == ENOTDIR) aion_fail("capability violation: symlink escapes Dir root");
            return -1;
        }
        cur = next_fd;
    }
    close(cur);
    return 0;
}

static int64_t aion_cap_dir_remove(AionCapDir d, AionStr rel) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    struct stat st;
    if (fstatat(pfd, leaf, &st, AT_SYMLINK_NOFOLLOW) != 0) { close(pfd); return -1; }
    if (S_ISLNK(st.st_mode)) { close(pfd); aion_fail("capability violation: symlink escapes Dir root"); }
    int rc = unlinkat(pfd, leaf, S_ISDIR(st.st_mode) ? AT_REMOVEDIR : 0);
    close(pfd);
    return rc == 0 ? 0 : -1;
}

static int64_t aion_cap_dir_rename(AionCapDir d, AionStr old_rel, AionStr new_rel) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    char old_leaf[1024];
    char new_leaf[1024];
    int opfd = aion_cap_dir_open_parent(d, old_rel, old_leaf, sizeof(old_leaf));
    if (opfd < 0) return -1;
    int npfd = aion_cap_dir_open_parent(d, new_rel, new_leaf, sizeof(new_leaf));
    if (npfd < 0) { close(opfd); return -1; }
    struct stat st;
    if (fstatat(opfd, old_leaf, &st, AT_SYMLINK_NOFOLLOW) == 0 && S_ISLNK(st.st_mode)) {
        close(opfd); close(npfd);
        aion_fail("capability violation: symlink escapes Dir root");
    }
    int rc = renameat(opfd, old_leaf, npfd, new_leaf);
    close(opfd);
    close(npfd);
    return rc == 0 ? 0 : -1;
}

static int64_t aion_cap_dir_write_atomic(AionCapDir d, AionStr rel, AionSliceU8 data) {
    aion_cap_dir_check(d);
    if (d->readonly) aion_fail("sandbox violation: read-only Dir");
    if (data == NULL) return -1;
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    // A fresh name per call and O_EXCL: concurrent calls never share a temp file
    // and an existing file is never truncated.
    static uint64_t aion_write_atomic_seq = 0;
    char tmp_leaf[1100];
    int fd = -1;
    for (int attempt = 0; attempt < 16 && fd < 0; attempt++) {
        uint64_t seq = __atomic_add_fetch(&aion_write_atomic_seq, 1ULL, __ATOMIC_RELAXED);
        int n = snprintf(tmp_leaf, sizeof(tmp_leaf), ".%s.aion.tmp.%d.%llu", leaf, (int)getpid(), (unsigned long long)seq);
        if (n <= 0 || (size_t)n >= sizeof(tmp_leaf)) break;
        fd = openat(pfd, tmp_leaf, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0644);
        if (fd < 0 && errno != EEXIST) break;
    }
    if (fd < 0) { close(pfd); return -1; }
    int64_t off = 0;
    while (off < data->len) {
        ssize_t n = write(fd, data->data + off, (size_t)(data->len - off));
        if (n <= 0) { close(fd); unlinkat(pfd, tmp_leaf, 0); close(pfd); return -1; }
        off += (int64_t)n;
    }
    if (fsync(fd) != 0) { close(fd); unlinkat(pfd, tmp_leaf, 0); close(pfd); return -1; }
    if (close(fd) != 0) { unlinkat(pfd, tmp_leaf, 0); close(pfd); return -1; }
    int rc = renameat(pfd, tmp_leaf, pfd, leaf);
    if (rc != 0) unlinkat(pfd, tmp_leaf, 0);
    close(pfd);
    return rc == 0 ? 0 : -1;
}

static int64_t aion_cap_dir_open(AionCapDir d, AionStr rel, int64_t mode) {
    aion_cap_dir_check(d);
    if (mode < 0 || mode > 3) aion_fail("capability violation: invalid Dir.open mode");
    if (mode > 0 && d->readonly) aion_fail("sandbox violation: read-only Dir");
    char leaf[1024];
    int pfd = aion_cap_dir_open_parent(d, rel, leaf, sizeof(leaf));
    if (pfd < 0) return -1;
    int flags = O_RDONLY | O_NOFOLLOW | O_CLOEXEC;
    if (mode == 1) flags = O_WRONLY | O_CREAT | O_TRUNC | O_NOFOLLOW | O_CLOEXEC;
    else if (mode == 2) flags = O_RDWR | O_CREAT | O_NOFOLLOW | O_CLOEXEC;
    else if (mode == 3) flags = O_WRONLY | O_CREAT | O_APPEND | O_NOFOLLOW | O_CLOEXEC;
    int fd = openat(pfd, leaf, flags, 0644);
    int saved = errno;
    close(pfd);
    if (fd < 0) {
        if (saved == ELOOP) aion_fail("capability violation: symlink escapes Dir root");
        return -1;
    }
    int64_t handle = aion_dir_fd_alloc(d->dir_id, fd, mode > 0 ? 1 : 0);
    if (handle < 0) {
        close(fd);
        return -1;
    }
    return handle;
}

static AionSliceU8 aion_cap_dir_fd_read(AionCapDir d, int64_t fd, int64_t max_bytes) {
    if (max_bytes < 0) max_bytes = 0;
    AionSliceU8 out = AionSliceU8_new(max_bytes);
    out->len = 0;
    AionDirFdSlot* slot;
    int os_fd = aion_dir_fd_get(d, fd, 0, &slot);
    ssize_t n = max_bytes > 0 ? read(os_fd, out->data, (size_t)max_bytes) : 0;
    aion_dir_fd_put(slot);
    if (n > 0) out->len = (int64_t)n;
    return out;
}

static int64_t aion_cap_dir_fd_write(AionCapDir d, int64_t fd, AionSliceU8 data) {
    AionDirFdSlot* slot;
    int os_fd = aion_dir_fd_get(d, fd, 1, &slot);
    int64_t total = 0;
    while (data != NULL && total < data->len) {
        ssize_t n = write(os_fd, data->data + total, (size_t)(data->len - total));
        if (n <= 0) break;
        total += (int64_t)n;
    }
    aion_dir_fd_put(slot);
    if (data == NULL) return -1;
    return total > 0 || data->len == 0 ? total : -1;
}

static int64_t aion_cap_dir_fd_seek(AionCapDir d, int64_t fd, int64_t offset, int64_t whence) {
    AionDirFdSlot* slot;
    int os_fd = aion_dir_fd_get(d, fd, 0, &slot);
    int w = SEEK_SET;
    if (whence == 1) w = SEEK_CUR;
    else if (whence == 2) w = SEEK_END;
    off_t pos = lseek(os_fd, (off_t)offset, w);
    aion_dir_fd_put(slot);
    return pos < 0 ? -1 : (int64_t)pos;
}

static int64_t aion_cap_dir_fd_fsync(AionCapDir d, int64_t fd) {
    AionDirFdSlot* slot;
    int os_fd = aion_dir_fd_get(d, fd, 1, &slot);
    int rc = fsync(os_fd);
    aion_dir_fd_put(slot);
    return rc == 0 ? 0 : -1;
}

static int64_t aion_cap_dir_fd_close(AionCapDir d, int64_t fd) {
    return aion_dir_fd_release(d, fd);
}

#include <signal.h>
#include <fcntl.h>
#include <pthread.h>

static AionSliceStr aion_cap_exec_fail(const char* msg) {
    AionSliceStr res = AionSliceStr_new(0);
    AionSliceStr_push(res, aion_str_lit("-1")); AionSliceStr_push(res, aion_str_lit("")); AionSliceStr_push(res, aion_str_lit(msg));
    return res;
}

typedef struct { char* data; size_t len, cap; } AionExecBuf;

// Ends the child and collects it. One we may not end (it runs as another user) is left alone.
static void aion_exec_end(pid_t pid) {
    if (kill(pid, SIGKILL) != 0 && errno == EPERM) return;
    while (waitpid(pid, NULL, 0) < 0 && errno == EINTR) {}
}

// Room for want bytes; over the memory cap the child is ended before we exit.
static void aion_exec_buf_grow(AionExecBuf* b, size_t want, pid_t pid) {
    size_t cap = b->cap ? b->cap : 1024;
    while (cap < want) {
        if (cap > SIZE_MAX / 2) aion_fail("exec output buffer overflow");
        cap *= 2;
    }
    if (cap == b->cap) return;
#ifdef AION_MAX_MEM_BYTES
    int64_t need = aion_live_bytes + (int64_t)(cap - b->cap);
    if (pid > 0 && need > AION_MAX_MEM_BYTES) {
        aion_exec_end(pid);
        aion_mem_over(need);
    }
#else
    (void)pid;
#endif
    aion_mem_track_add((int64_t)(cap - b->cap));
    b->data = (char*)aion_xrealloc(b->data, cap);
    b->cap = cap;
}

static void aion_exec_buf_push(AionSliceStr res, AionExecBuf* b) {
    AionStr s = aion_str_alloc((int64_t)b->len);
    if (b->len > 0) memcpy((char*)s.data, b->data, b->len);
    AionSliceStr_push(res, s); aion_str_dec(s);
    aion_mem_track_sub((int64_t)b->cap);
    free(b->data);
}

// Milliseconds until the deadline, for poll: -1 without one, 0 when it has passed.
static int aion_exec_left_ms(int64_t deadline) {
    if (deadline < 0) return -1;
    int64_t left = deadline - aion_time_ms();
    return left <= 0 ? 0 : left > INT32_MAX ? INT32_MAX : (int)left;
}

// chdir_fd >= 0: the child runs in that folder (fchdir); the call closes it. show: the child
// writes to our own output. limit_ms > 0: the child is ended then, and a 4th entry says so.
static AionSliceStr aion_cap_exec_impl(AionCapExec ex, AionStr prog, AionSliceStr args, int chdir_fd, const char* stdin_data, int64_t stdin_len, int show, int64_t limit_ms) {
    aion_cap_check_token(ex._token, "capability violation: uninitialized Exec ticket");
#if defined(AION_SANDBOX_MODE) && !defined(AION_SANDBOX_ALLOW_EXEC)
    (void)prog; (void)args; (void)stdin_data; (void)stdin_len; (void)show; (void)limit_ms;
    if (chdir_fd >= 0) close(chdir_fd);
    aion_fail("sandbox violation: exec capability denied");
#endif
    int has_nul = prog.len > 0 && memchr(prog.data, 0, (size_t)prog.len) != NULL;
    for (int64_t i = 0; args != NULL && i < args->len && !has_nul; i++) {
        if (args->data[i].len > 0 && memchr(args->data[i].data, 0, (size_t)args->data[i].len) != NULL) has_nul = 1;
    }
    if (prog.len <= 0 || has_nul) {
        if (chdir_fd >= 0) close(chdir_fd);
        return aion_cap_exec_fail(prog.len <= 0 ? "empty program" : "NUL byte in program or argument");
    }
    int out_pipe[2], err_pipe[2], in_pipe[2], exec_err_pipe[2];
    int has_in = (stdin_data != NULL);
    if (aion_pipe_cloexec(out_pipe) != 0) { if (chdir_fd >= 0) close(chdir_fd); return aion_cap_exec_fail("pipe failed"); }
    if (aion_pipe_cloexec(err_pipe) != 0) { close(out_pipe[0]); close(out_pipe[1]); if (chdir_fd >= 0) close(chdir_fd); return aion_cap_exec_fail("pipe failed"); }
    if (aion_pipe_cloexec(exec_err_pipe) != 0) { close(out_pipe[0]); close(out_pipe[1]); close(err_pipe[0]); close(err_pipe[1]); if (chdir_fd >= 0) close(chdir_fd); return aion_cap_exec_fail("pipe failed"); }
    if (has_in && aion_pipe_cloexec(in_pipe) != 0) {
        close(out_pipe[0]); close(out_pipe[1]); close(err_pipe[0]); close(err_pipe[1]); close(exec_err_pipe[0]); close(exec_err_pipe[1]);
        if (chdir_fd >= 0) close(chdir_fd);
        return aion_cap_exec_fail("pipe failed");
    }
    AionSliceStr res = AionSliceStr_new(0);

    int64_t argc = args ? args->len : 0;
    char** argv = (char**)aion_scratch_alloc(argc + 2, (int64_t)sizeof(char*), 0);
    char* prog_c = (char*)aion_scratch_alloc(prog.len + 1, 1, 0);
    memcpy(prog_c, prog.data, (size_t)prog.len);
    prog_c[prog.len] = '\0';
    argv[0] = prog_c;
    for (int64_t i = 0; i < argc; i++) {
        AionStr a = args->data[i];
        char* ac = (char*)aion_scratch_alloc(a.len + 1, 1, 0);
        if (a.len > 0) memcpy(ac, a.data, (size_t)a.len);
        ac[a.len] = '\0';
        argv[i + 1] = ac;
    }
    argv[argc + 1] = NULL;

    int64_t deadline = -1;
    if (limit_ms > 0) {
        int64_t now = aion_time_ms();
        if (limit_ms <= INT64_MAX - now) deadline = now + limit_ms;
    }
    if (show) fflush(stdout);
    // Started with SIGCHLD ignored, Linux would throw the exit codes of our children away.
    struct sigaction chld;
    if (sigaction(SIGCHLD, NULL, &chld) == 0 && chld.sa_handler == SIG_IGN) signal(SIGCHLD, SIG_DFL);
    pid_t pid = fork();
    if (pid == 0) {
        if (has_in) dup2(in_pipe[0], STDIN_FILENO);
        if (!show) {
            dup2(out_pipe[1], STDOUT_FILENO);
            dup2(err_pipe[1], STDERR_FILENO);
        }
        if (chdir_fd >= 0 && fchdir(chdir_fd) != 0) {
            int err = errno;
            ssize_t _w = write(exec_err_pipe[1], &err, sizeof(err)); (void)_w;
            _exit(127);
        }
        aion_exec_child_close_fds(exec_err_pipe[1]);
        execvp(argv[0], argv);
        int err = errno;
        ssize_t _w = write(exec_err_pipe[1], &err, sizeof(err)); (void)_w;
        _exit(127);
    }

    aion_scratch_free(argv[0], prog.len + 1, 1);
    for (int64_t i = 0; i < argc; i++) aion_scratch_free(argv[i + 1], args->data[i].len + 1, 1);
    aion_scratch_free(argv, argc + 2, (int64_t)sizeof(char*));
    if (chdir_fd >= 0) close(chdir_fd);

    close(out_pipe[1]);
    close(err_pipe[1]);
    close(exec_err_pipe[1]);
    if (has_in) close(in_pipe[0]);
    if (pid < 0) {
        close(out_pipe[0]); close(err_pipe[0]); close(exec_err_pipe[0]);
        if (has_in) close(in_pipe[1]);
        AionSliceStr_push(res, aion_str_lit("-1")); AionSliceStr_push(res, aion_str_lit("")); AionSliceStr_push(res, aion_str_lit("fork failed"));
        return res;
    }

    // A child that exits without reading its input must not kill us: block SIGPIPE
    // in this thread only, and consume one raised by our own write before unblocking.
    sigset_t pipe_set, old_mask;
    int in_open = has_in && stdin_len > 0;
    if (has_in) {
        sigemptyset(&pipe_set);
        sigaddset(&pipe_set, SIGPIPE);
        pthread_sigmask(SIG_BLOCK, &pipe_set, &old_mask);
#ifdef F_SETNOSIGPIPE
        fcntl(in_pipe[1], F_SETNOSIGPIPE, 1);  // macOS may deliver SIGPIPE to another thread
#endif
        fcntl(in_pipe[1], F_SETFL, O_NONBLOCK);
        if (!in_open) close(in_pipe[1]);
    }

    // Input and output move together: a child may answer before it has read everything.
    AionExecBuf bufs[2] = {{NULL, 0, 0}, {NULL, 0, 0}};
    int out_fds[2] = {out_pipe[0], err_pipe[0]};
    int live[2] = {!show, !show};
    int64_t in_off = 0;
    int timed_out = 0;
    while (live[0] || live[1] || in_open) {
        struct pollfd pfds[3];
        for (int i = 0; i < 2; i++) { pfds[i].fd = live[i] ? out_fds[i] : -1; pfds[i].events = POLLIN; pfds[i].revents = 0; }
        pfds[2].fd = in_open ? in_pipe[1] : -1; pfds[2].events = POLLOUT; pfds[2].revents = 0;
        int left = aion_exec_left_ms(deadline);
        if (left == 0) { timed_out = 1; break; }
        if (poll(pfds, 3, left) < 0) {
            if (errno == EINTR) continue;
            break;
        }
        for (int i = 0; i < 2; i++) {
            if (!live[i] || pfds[i].revents == 0) continue;
            aion_exec_buf_grow(&bufs[i], bufs[i].len + 4096, pid);
            ssize_t n = read(out_fds[i], bufs[i].data + bufs[i].len, bufs[i].cap - bufs[i].len);
            if (n > 0) bufs[i].len += (size_t)n;
            else if (n == 0 || errno != EINTR) live[i] = 0;
        }
        if (in_open && pfds[2].revents != 0) {
            ssize_t n = write(in_pipe[1], stdin_data + in_off, (size_t)(stdin_len - in_off));
            if (n > 0) in_off += (int64_t)n;
            if (in_off == stdin_len || (n <= 0 && errno != EAGAIN && errno != EINTR)) {
                close(in_pipe[1]);
                in_open = 0;
            }
        }
    }
    if (timed_out) aion_exec_end(pid);  // before its pipes close, so that it ends by this
    if (in_open) close(in_pipe[1]);
    if (has_in) {
        sigset_t pend;
        sigpending(&pend);
        if (sigismember(&pend, SIGPIPE) && !sigismember(&old_mask, SIGPIPE)) {
            int got;
            sigwait(&pipe_set, &got);
        }
        pthread_sigmask(SIG_SETMASK, &old_mask, NULL);
    }
    close(out_pipe[0]);
    close(err_pipe[0]);

    // The output is over, the child may not be: wait for it, to the deadline at most.
    int status = -1;  // no exit code
    pid_t gone = timed_out ? pid : 0;
    for (int nap = 1; deadline >= 0 && !timed_out; nap = nap < 20 ? nap * 2 : 20) {
        gone = waitpid(pid, &status, WNOHANG);
        if (gone == pid || (gone < 0 && errno != EINTR)) break;
        int left = aion_exec_left_ms(deadline);
        if (left == 0) { timed_out = 1; aion_exec_end(pid); }
        else poll(NULL, 0, nap < left ? nap : left);
    }
    if (!timed_out && gone != pid) while (waitpid(pid, &status, 0) < 0 && errno == EINTR) {}

    int exec_errno = 0;
    ssize_t en = read(exec_err_pipe[0], &exec_errno, sizeof(exec_errno));
    close(exec_err_pipe[0]);

    int64_t code = -1;
    if (en == (ssize_t)sizeof(exec_errno)) {
        const char* em = strerror(exec_errno);
        bufs[1].len = strlen(em);
        aion_exec_buf_grow(&bufs[1], bufs[1].len, 0);
        memcpy(bufs[1].data, em, bufs[1].len);
    } else if (timed_out) {
        code = 128 + SIGKILL;
    } else if (WIFEXITED(status)) {
        code = (int64_t)WEXITSTATUS(status);
    } else if (WIFSIGNALED(status)) {
        code = 128 + (int64_t)WTERMSIG(status);
    }

    AionStr code_s = aion_i64_to_str(code);
    AionSliceStr_push(res, code_s); aion_str_dec(code_s);
    aion_exec_buf_push(res, &bufs[0]);
    aion_exec_buf_push(res, &bufs[1]);
    if (timed_out) AionSliceStr_push(res, aion_str_lit("timeout"));
    return res;
}

static AionSliceStr aion_cap_exec_run_capture(AionCapExec ex, AionStr prog, AionSliceStr args) {
    return aion_cap_exec_impl(ex, prog, args, -1, NULL, 0, 0, 0);
}

static AionSliceStr aion_cap_exec_run_capture_dir(AionCapExec ex, AionStr prog, AionSliceStr args, AionCapDir dir) {
    aion_cap_dir_check(dir);
    int dfd = aion_cap_dir_open_root(dir);
    if (dfd < 0) return aion_cap_exec_fail("Dir folder not available");
    return aion_cap_exec_impl(ex, prog, args, dfd, NULL, 0, 0, 0);
}

static AionSliceStr aion_cap_exec_run_capture_in(AionCapExec ex, AionStr prog, AionSliceStr args, AionStr stdin_data) {
    return aion_cap_exec_impl(ex, prog, args, -1, stdin_data.data, stdin_data.len, 0, 0);
}

static AionSliceStr aion_cap_exec_run_opts(AionCapExec ex, AionStr prog, AionSliceStr args, int64_t has_in, AionStr in_data, int64_t show, int64_t limit_ms) {
    return aion_cap_exec_impl(ex, prog, args, -1, !has_in ? NULL : in_data.data ? in_data.data : "", in_data.len, show != 0, limit_ms);
}

static AionSliceStr aion_cap_exec_run_dir_opts(AionCapExec ex, AionStr prog, AionSliceStr args, AionCapDir dir, int64_t has_in, AionStr in_data, int64_t show, int64_t limit_ms) {
    aion_cap_dir_check(dir);
    int dfd = aion_cap_dir_open_root(dir);
    if (dfd < 0) return aion_cap_exec_fail("Dir folder not available");
    return aion_cap_exec_impl(ex, prog, args, dfd, !has_in ? NULL : in_data.data ? in_data.data : "", in_data.len, show != 0, limit_ms);
}
#endif // !AION_SIM_MODE

static inline int64_t aion_cap_io_println(AionStr s) {
    aion_print_s(s);
    aion_print_str("\n");
    fflush(stdout);
    return 0;
}
`
