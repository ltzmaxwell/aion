package main

import "aionc/internal/cruntime"

const (
	aionCRuntimeHeader       = cruntime.Header
	aionCSysRuntime          = cruntime.Sys
	aionCNetRuntime          = cruntime.Net
	aionCNetUnixRuntime      = cruntime.NetUnix
	aionCNetAddrClass        = cruntime.NetAddrClass
	aionCThreadsRuntime      = cruntime.Threads
	aionCCapsRuntime         = cruntime.Caps
	aionCCryptoRuntime       = cruntime.Crypto
	aionCTlsOpenSSLRuntime   = cruntime.TlsOpenSSL
	aionCGPURuntime          = cruntime.GPU
	aionCSimRuntime          = cruntime.Sim
	aionCSimdRuntime         = cruntime.Simd
	aionCSimdI32SliceHelpers = cruntime.SimdI32SliceHelpers
	aionCSandboxOSRuntime    = cruntime.SandboxOS
	aionCSqliteRuntime       = cruntime.Sqlite
	wideRuntimeC             = cruntime.Wide
)
