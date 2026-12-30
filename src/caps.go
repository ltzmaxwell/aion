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
		case "write_timeout":
			return capMethodSpec{3, TypeRef{Name: "i64", Span: sp}}, true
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
		case "socketpair":
			return capMethodSpec{0, TypeRef{Name: "Slice", DType: "i64", Span: sp}}, true
		case "set_nonblocking":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "try_accept":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "try_read":
			return capMethodSpec{2, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "try_write_bytes":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "poller_new":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "poller_add", "poller_mod":
			return capMethodSpec{3, TypeRef{Name: "i64", Span: sp}}, true
		case "poller_del":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "poller_wait":
			return capMethodSpec{3, TypeRef{Name: "Slice", DType: "i64", Span: sp}}, true
		case "poller_wake", "poller_close":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_client_new":
			return capMethodSpec{4, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_server_new":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_feed":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_drain":
			return capMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "tls_handshake":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_read":
			return capMethodSpec{2, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "tls_write":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_shutdown", "tls_pending", "tls_free":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_last_err":
			return capMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "tls_version":
			return capMethodSpec{0, TypeRef{Name: "str", Span: sp}}, true
		}
	case "Clock":
		switch method {
		case "now_ms", "wall_ms", "timer_thread_starts":
			return capMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "sleep_ms", "timer_cancel":
			return capMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "timer_schedule":
			return capMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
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
		case "write_timeout":
			fc, ft := argv(0)
			sc, _ := argv(1)
			mc, mt := argv(2)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tcp_write_timeout(%s, %s, %s))", recvC, g.val(fc, ft, "i64"), sc, g.val(mc, mt, "i64")), "i64"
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
		case "socketpair":
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_net_socketpair())", recvC), "slice:i64"), "slice:i64"
		case "set_nonblocking":
			fc, ft := argv(0)
			bc, bt := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_net_set_nonblocking(%s, %s ? 1LL : 0LL))", recvC, g.val(fc, ft, "i64"), g.val(bc, bt, "bool")), "i64"
		case "try_accept":
			fc, ft := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_net_try_accept(%s))", recvC, g.val(fc, ft, "i64")), "i64"
		case "try_read":
			fc, ft := argv(0)
			nc, nt := argv(1)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_net_try_read(%s, %s))", recvC, g.val(fc, ft, "i64"), g.val(nc, nt, "i64")), "slice:u8"), "slice:u8"
		case "try_write_bytes":
			fc, ft := argv(0)
			dc, _ := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_net_try_write_bytes(%s, %s))", recvC, g.val(fc, ft, "i64"), dc), "i64"
		case "poller_new":
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_poller_new())", recvC), "i64"
		case "poller_add":
			pc, pt := argv(0)
			fc, ft := argv(1)
			ec, et := argv(2)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_poller_add(%s, %s, %s))", recvC, g.val(pc, pt, "i64"), g.val(fc, ft, "i64"), g.val(ec, et, "i64")), "i64"
		case "poller_mod":
			pc, pt := argv(0)
			fc, ft := argv(1)
			ec, et := argv(2)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_poller_mod(%s, %s, %s))", recvC, g.val(pc, pt, "i64"), g.val(fc, ft, "i64"), g.val(ec, et, "i64")), "i64"
		case "poller_del":
			pc, pt := argv(0)
			fc, ft := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_poller_del(%s, %s))", recvC, g.val(pc, pt, "i64"), g.val(fc, ft, "i64")), "i64"
		case "poller_wait":
			pc, pt := argv(0)
			mc, mt := argv(1)
			tc, tt := argv(2)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_poller_wait(%s, %s, %s))", recvC, g.val(pc, pt, "i64"), g.val(mc, mt, "i64"), g.val(tc, tt, "i64")), "slice:i64"), "slice:i64"
		case "poller_wake":
			pc, pt := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_poller_wake(%s))", recvC, g.val(pc, pt, "i64")), "i64"
		case "poller_close":
			pc, pt := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_poller_close(%s))", recvC, g.val(pc, pt, "i64")), "i64"
		case "tls_client_new":
			hc, _ := argv(0)
			cac, _ := argv(1)
			sc, st := argv(2)
			nc, nt := argv(3)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_client_new(%s, %s, %s ? 1LL : 0LL, %s))", recvC, hc, cac, g.val(sc, st, "bool"), g.val(nc, nt, "i64")), "i64"
		case "tls_server_new":
			cc, _ := argv(0)
			kc, _ := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_server_new(%s, %s))", recvC, cc, kc), "i64"
		case "tls_feed":
			hc, ht := argv(0)
			dc, _ := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_feed(%s, %s))", recvC, g.val(hc, ht, "i64"), dc), "i64"
		case "tls_drain":
			hc, ht := argv(0)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_drain(%s))", recvC, g.val(hc, ht, "i64")), "slice:u8"), "slice:u8"
		case "tls_handshake":
			hc, ht := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_handshake(%s))", recvC, g.val(hc, ht, "i64")), "i64"
		case "tls_read":
			hc, ht := argv(0)
			mc, mt := argv(1)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_read(%s, %s))", recvC, g.val(hc, ht, "i64"), g.val(mc, mt, "i64")), "slice:u8"), "slice:u8"
		case "tls_write":
			hc, ht := argv(0)
			dc, _ := argv(1)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_write(%s, %s))", recvC, g.val(hc, ht, "i64"), dc), "i64"
		case "tls_shutdown":
			hc, ht := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_shutdown(%s))", recvC, g.val(hc, ht, "i64")), "i64"
		case "tls_pending":
			hc, ht := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_pending(%s))", recvC, g.val(hc, ht, "i64")), "i64"
		case "tls_last_err":
			hc, ht := argv(0)
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_last_err(%s))", recvC, g.val(hc, ht, "i64")), "str"), "str"
		case "tls_free":
			hc, ht := argv(0)
			return fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_free(%s))", recvC, g.val(hc, ht, "i64")), "i64"
		case "tls_version":
			return g.hoistTemp(fmt.Sprintf("(aion_cap_check_net(%s), aion_tls_sys_version())", recvC), "str"), "str"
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
		case "timer_schedule":
			dc, dt := argv(0)
			fc, ft := argv(1)
			g.tempSeq++
			tmp := fmt.Sprintf("_tmr_%d", g.tempSeq)
			fmt.Fprintf(&g.stmtPre, "aion_cap_check_clock(%s);\n%s %s = %s;\nif (%s.fn == NULL) %s;\n", recvC, cType(ft), tmp, fc, tmp, formatCheckFailC(CheckNilFunc))
			return fmt.Sprintf("aion_timer_schedule(%s, %s.fn, %s.env, %s.inc, %s.dec)", g.val(dc, dt, "i64"), tmp, tmp, tmp, tmp), "i64"
		case "timer_cancel":
			ic, it := argv(0)
			return fmt.Sprintf("(aion_cap_check_clock(%s), aion_timer_cancel(%s))", recvC, g.val(ic, it, "i64")), "i64"
		case "timer_thread_starts":
			return fmt.Sprintf("(aion_cap_check_clock(%s), aion_timer_thread_starts())", recvC), "i64"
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
