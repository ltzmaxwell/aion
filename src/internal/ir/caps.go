package ir

import "strings"

// First-class non-forgeable capability tickets (DESIGN.md Pillars 1 & 3):
// OS, Dir, Net, Clock, Rand, Spawn, IO, GPU.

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

type CapMethodSpec struct {
	NArgs int
	Ret   TypeRef
}

func capMethodLookup(capName, method string, sp Span) (CapMethodSpec, bool) {
	switch capName {
	case "OS":
		switch method {
		case "dir":
			return CapMethodSpec{1, TypeRef{Name: "Dir", Span: sp}}, true
		case "net":
			return CapMethodSpec{0, TypeRef{Name: "Net", Span: sp}}, true
		case "clock":
			return CapMethodSpec{0, TypeRef{Name: "Clock", Span: sp}}, true
		case "rand":
			return CapMethodSpec{0, TypeRef{Name: "Rand", Span: sp}}, true
		case "rand_seeded":
			return CapMethodSpec{1, TypeRef{Name: "Rand", Span: sp}}, true
		case "spawn":
			return CapMethodSpec{0, TypeRef{Name: "Spawn", Span: sp}}, true
		case "io":
			return CapMethodSpec{0, TypeRef{Name: "IO", Span: sp}}, true
		case "gpu":
			return CapMethodSpec{0, TypeRef{Name: "GPU", Span: sp}}, true
		case "exec":
			return CapMethodSpec{0, TypeRef{Name: "Exec", Span: sp}}, true
		case "env":
			return CapMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "has_env":
			return CapMethodSpec{1, TypeRef{Name: "bool", Span: sp}}, true
		case "args":
			return CapMethodSpec{0, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "temp_dir":
			return CapMethodSpec{0, TypeRef{Name: "str", Span: sp}}, true
		case "csprng_bytes":
			return CapMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "trap_shutdown":
			return CapMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "shutdown_requested":
			return CapMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Dir":
		switch method {
		case "read_str":
			return CapMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "write_str":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "read_bytes":
			return CapMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "mmap_bytes":
			return CapMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "read_range":
			return CapMethodSpec{3, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "write_bytes":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "write_atomic":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "file_size":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "stat_is_dir":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "stat_mtime_ms":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "mkdir_all":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "remove":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "rename":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "open":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "fd_read":
			return CapMethodSpec{2, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "fd_write":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "fd_seek":
			return CapMethodSpec{3, TypeRef{Name: "i64", Span: sp}}, true
		case "fd_fsync":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "fd_close":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "exists":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "sub":
			return CapMethodSpec{1, TypeRef{Name: "Dir", Span: sp}}, true
		case "list":
			return CapMethodSpec{0, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "list_dir":
			return CapMethodSpec{1, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		}
	case "Exec":
		switch method {
		case "run_capture":
			return CapMethodSpec{2, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "run_capture_dir":
			return CapMethodSpec{3, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "run_capture_in":
			return CapMethodSpec{3, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "run_opts":
			return CapMethodSpec{6, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "run_dir_opts":
			return CapMethodSpec{7, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		}
	case "Net":
		switch method {
		case "listen", "listen_shared":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "listen_addr":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "peer_addr":
			return CapMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "shutdown":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "connect":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "connect_timeout":
			return CapMethodSpec{3, TypeRef{Name: "i64", Span: sp}}, true
		case "accept_timeout":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "read":
			return CapMethodSpec{2, TypeRef{Name: "str", Span: sp}}, true
		case "write":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "write_timeout":
			return CapMethodSpec{3, TypeRef{Name: "i64", Span: sp}}, true
		case "read_bytes":
			return CapMethodSpec{2, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "write_bytes":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "set_timeout":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "close":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "port":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "lookup_host":
			return CapMethodSpec{1, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "udp_bind":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "udp_send_to":
			return CapMethodSpec{4, TypeRef{Name: "i64", Span: sp}}, true
		case "udp_recv_from":
			return CapMethodSpec{3, TypeRef{Name: "Slice", DType: "str", Span: sp}}, true
		case "unix_listen":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "unix_connect":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "socketpair":
			return CapMethodSpec{0, TypeRef{Name: "Slice", DType: "i64", Span: sp}}, true
		case "set_nonblocking":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "try_accept":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "try_read":
			return CapMethodSpec{2, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "try_write_bytes":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "poller_new":
			return CapMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "poller_add", "poller_mod":
			return CapMethodSpec{3, TypeRef{Name: "i64", Span: sp}}, true
		case "poller_del":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "poller_wait":
			return CapMethodSpec{3, TypeRef{Name: "Slice", DType: "i64", Span: sp}}, true
		case "poller_wake", "poller_close":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_client_new":
			return CapMethodSpec{4, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_server_new":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_feed":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_drain":
			return CapMethodSpec{1, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "tls_handshake":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_read":
			return CapMethodSpec{2, TypeRef{Name: "Slice", DType: "u8", Span: sp}}, true
		case "tls_write":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_shutdown", "tls_pending", "tls_free":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "tls_last_err":
			return CapMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		case "tls_version":
			return CapMethodSpec{0, TypeRef{Name: "str", Span: sp}}, true
		}
	case "Clock":
		switch method {
		case "now_ms", "wall_ms", "timer_thread_starts":
			return CapMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "sleep_ms", "timer_cancel":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "timer_schedule":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Rand":
		switch method {
		case "next_i64":
			return CapMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "range":
			return CapMethodSpec{2, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "Spawn":
		switch method {
		case "run":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "join":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		}
	case "IO":
		switch method {
		case "println", "print":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "args_len":
			return CapMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "args_get":
			return CapMethodSpec{1, TypeRef{Name: "str", Span: sp}}, true
		}
	case "GPU":
		switch method {
		case "is_available":
			return CapMethodSpec{0, TypeRef{Name: "i64", Span: sp}}, true
		case "backend_name":
			return CapMethodSpec{0, TypeRef{Name: "str", Span: sp}}, true
		case "set_deterministic":
			return CapMethodSpec{1, TypeRef{Name: "i64", Span: sp}}, true
		case "sgemm", "sgemm_nt", "sgemm_tn", "bf16_matmul_nt", "matmul_q8_0":
			return CapMethodSpec{5, TypeRef{Name: "Slice", DType: "f32", Span: sp}}, true
		case "matvec_q8_0", "matvec_q4_0":
			return CapMethodSpec{4, TypeRef{Name: "Slice", DType: "f32", Span: sp}}, true
		case "bf16_to_f32", "f16_to_f32":
			return CapMethodSpec{2, TypeRef{Name: "Slice", DType: "f32", Span: sp}}, true
		case "causal_attn_fwd":
			return CapMethodSpec{10, TypeRef{Name: "i64", Span: sp}}, true
		case "causal_attn_bwd":
			return CapMethodSpec{13, TypeRef{Name: "i64", Span: sp}}, true
		case "adamw_step":
			return CapMethodSpec{12, TypeRef{Name: "i64", Span: sp}}, true
		}
	}
	return CapMethodSpec{}, false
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
