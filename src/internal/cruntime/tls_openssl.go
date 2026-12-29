package cruntime

// TlsOpenSSL provides a capability-isolated OpenSSL 3 memory-BIO (`BIO_s_mem`)
// runtime for `std/tls/sys` and `std/https`.
//
// Security invariants:
//   - OpenSSL NEVER touches raw OS socket file descriptors; all wire bytes flow
//     through Aion's capability-gated, generation-checked `std/net` handles.
//   - Uses a private `OSSL_LIB_CTX` initialized with `OPENSSL_INIT_NO_LOAD_CONFIG`
//     so `OPENSSL_CONF` / `SSL_CERT_FILE` / `SSL_CERT_DIR` cannot hijack verification.
//   - Always enforces `SSL_VERIFY_PEER`, TLS >= 1.2, SAN hostname/IP verification
//     (`X509_CHECK_FLAG_NO_PARTIAL_WILDCARDS | X509_CHECK_FLAG_NEVER_CHECK_SUBJECT`),
//     no tickets/session cache, explicit system-roots opt-in vs `CustomCaPem`, and
//     mandatory deterministic `Clock` verification via `X509_VERIFY_PARAM_set_time`.
//   - Server cert/key PEMs are parsed strictly from memory with a fail-closed
//     password callback returning `-1` (never prompts stdin, rejects even empty-password
//     encrypted keys) and cleansed via `OPENSSL_cleanse`.
//   - Generational handle table with refcounted delayed free (UAF-proof across threads),
//     `aion_mem_track_*` + `aion_live_allocs` accounting, and single-owner-thread guard.
const TlsOpenSSL = `
#if defined(AION_SIM_MODE)
#error "std/tls/sys (OpenSSL) is disabled in deterministic --sim mode"
#endif

#include <openssl/ssl.h>
#include <openssl/err.h>
#include <openssl/x509.h>
#include <openssl/x509v3.h>
#include <openssl/pem.h>
#include <openssl/crypto.h>
#include <openssl/bio.h>
#include <arpa/inet.h>

#if OPENSSL_VERSION_NUMBER < 0x30000000L
#error "std/tls/sys requires OpenSSL 3.0 or newer"
#endif

#define AION_TLS_MAX_SLOTS 512

typedef struct {
    int in_use;
    int closing;
    uint32_t refs;
    uint32_t gen;
    SSL_CTX* ctx;
    SSL* ssl;
    BIO* rbio; // owned by ssl after SSL_set_bio
    BIO* wbio; // owned by ssl after SSL_set_bio
    pthread_t owner;
    int is_server;
    int peer_shutdown;
    char last_err[256];
} AionTlsSlot;

AION_GLOBAL pthread_once_t aion_tls_once AION_INIT(PTHREAD_ONCE_INIT);
AION_GLOBAL OSSL_LIB_CTX* aion_tls_libctx AION_INIT(NULL);
AION_GLOBAL pthread_mutex_t aion_tls_mu AION_INIT(PTHREAD_MUTEX_INITIALIZER);
AION_GLOBAL AionTlsSlot aion_tls_tab[AION_TLS_MAX_SLOTS];
AION_GLOBAL uint32_t aion_tls_next_gen AION_INIT(1);
AION_GLOBAL char aion_tls_init_err[256];

static AionStr aion_tls_str_copy_cstr(const char* s) {
    if (!s || s[0] == '\0') return aion_str_lit("");
    size_t n = strlen(s);
    AionStr out = aion_str_alloc((int64_t)n);
    memcpy((void*)out.data, s, n);
    return out;
}

static void aion_tls_global_init_impl(void) {
    if (!OPENSSL_init_ssl(OPENSSL_INIT_NO_LOAD_CONFIG, NULL)) {
        snprintf(aion_tls_init_err, sizeof(aion_tls_init_err), "OPENSSL_init_ssl failed");
        return;
    }
    aion_tls_libctx = OSSL_LIB_CTX_new();
    if (!aion_tls_libctx) {
        snprintf(aion_tls_init_err, sizeof(aion_tls_init_err), "OSSL_LIB_CTX_new failed");
        return;
    }
}

static int aion_tls_ensure_init(void) {
    pthread_once(&aion_tls_once, aion_tls_global_init_impl);
    return aion_tls_libctx != NULL;
}

static int aion_tls_no_passwd_cb(char* buf, int size, int rwflag, void* userdata) {
    (void)buf;
    (void)size;
    (void)rwflag;
    (void)userdata;
    // Fail closed: return -1 (error) so encrypted keys are rejected even if encrypted with "".
    return -1;
}

static void aion_tls_capture_err(char* dst, size_t dst_sz, const char* fallback) {
    unsigned long e = ERR_get_error();
    if (e != 0) {
        ERR_error_string_n(e, dst, dst_sz);
        ERR_clear_error();
    } else if (fallback && fallback[0]) {
        snprintf(dst, dst_sz, "%s", fallback);
    } else {
        snprintf(dst, dst_sz, "TLS operation failed");
    }
}

static int aion_tls_decode_handle(int64_t h, int* out_idx, uint32_t* out_gen) {
    if (h <= 0) return 0;
    uint64_t u = (uint64_t)h;
    int idx = (int)(u & 0xFFFFULL);
    uint32_t gen = (uint32_t)(u >> 16);
    if (idx < 0 || idx >= AION_TLS_MAX_SLOTS || gen == 0) return 0;
    *out_idx = idx;
    *out_gen = gen;
    return 1;
}

static AionTlsSlot* aion_tls_get_slot_locked(int64_t h) {
    int idx = 0;
    uint32_t gen = 0;
    if (!aion_tls_decode_handle(h, &idx, &gen)) return NULL;
    AionTlsSlot* s = &aion_tls_tab[idx];
    if (!s->in_use || s->closing || s->gen != gen || !s->ssl) return NULL;
    return s;
}

// Acquires a reference on the slot after verifying liveness and owner-thread affinity.
// Caller MUST pair every non-NULL return with aion_tls_slot_release.
static AionTlsSlot* aion_tls_slot_acquire(int64_t h, int* out_not_owner) {
    if (out_not_owner) *out_not_owner = 0;
    pthread_mutex_lock(&aion_tls_mu);
    AionTlsSlot* s = aion_tls_get_slot_locked(h);
    if (!s) {
        pthread_mutex_unlock(&aion_tls_mu);
        return NULL;
    }
    if (!pthread_equal(s->owner, pthread_self())) {
        snprintf(s->last_err, sizeof(s->last_err), "TLS connection accessed from non-owner thread");
        pthread_mutex_unlock(&aion_tls_mu);
        if (out_not_owner) *out_not_owner = 1;
        return NULL;
    }
    s->refs++;
    pthread_mutex_unlock(&aion_tls_mu);
    return s;
}

static void aion_tls_destroy_slot_resources(SSL* ssl, SSL_CTX* ctx) {
    if (ssl) SSL_free(ssl);
    if (ctx) SSL_CTX_free(ctx);
    aion_mem_track_sub(4096);
    __atomic_sub_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
}

static void aion_tls_slot_release(AionTlsSlot* s) {
    if (!s) return;
    SSL* ssl_to_free = NULL;
    SSL_CTX* ctx_to_free = NULL;
    pthread_mutex_lock(&aion_tls_mu);
    if (s->refs > 0) s->refs--;
    if (s->closing && s->refs == 0 && s->in_use) {
        ssl_to_free = s->ssl;
        ctx_to_free = s->ctx;
        s->in_use = 0;
        s->closing = 0;
        s->gen = 0;
        s->ssl = NULL;
        s->ctx = NULL;
        s->rbio = NULL;
        s->wbio = NULL;
        s->last_err[0] = '\0';
    }
    pthread_mutex_unlock(&aion_tls_mu);
    if (ssl_to_free || ctx_to_free) {
        aion_tls_destroy_slot_resources(ssl_to_free, ctx_to_free);
    }
}

static int aion_tls_load_ca_pem_mem(SSL_CTX* ctx, const uint8_t* pem, size_t pem_len) {
    if (!pem || pem_len == 0 || pem_len > 16 * 1024 * 1024) return 0;
    BIO* bio = BIO_new_mem_buf(pem, (int)pem_len);
    if (!bio) return 0;
    X509_STORE* store = SSL_CTX_get_cert_store(ctx);
    if (!store) {
        BIO_free(bio);
        return 0;
    }
    int count = 0;
    ERR_clear_error();
    for (;;) {
        X509* cert = PEM_read_bio_X509(bio, NULL, aion_tls_no_passwd_cb, NULL);
        if (!cert) {
            unsigned long e = ERR_peek_last_error();
            if (e != 0 && ERR_GET_REASON(e) != PEM_R_NO_START_LINE) {
                ERR_clear_error();
                BIO_free(bio);
                return 0;
            }
            break;
        }
        if (X509_STORE_add_cert(store, cert) == 1) {
            count++;
        } else {
            unsigned long err = ERR_peek_last_error();
            if (ERR_GET_REASON(err) == X509_R_CERT_ALREADY_IN_HASH_TABLE) {
                ERR_clear_error();
                count++;
            } else {
                X509_free(cert);
                BIO_free(bio);
                return 0;
            }
        }
        X509_free(cert);
    }
    ERR_clear_error();
    BIO_free(bio);
    return count > 0;
}

static int aion_tls_load_system_cas(SSL_CTX* ctx) {
    static const char* const ca_paths[] = {
#if defined(__APPLE__)
        "/opt/homebrew/etc/openssl@3/cert.pem",
        "/usr/local/etc/openssl@3/cert.pem",
        "/etc/ssl/cert.pem",
#else
        "/etc/ssl/certs/ca-certificates.crt",
        "/etc/pki/tls/certs/ca-bundle.crt",
        "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
        "/etc/ssl/ca-bundle.pem",
        "/etc/ssl/cert.pem",
#endif
        NULL
    };
    for (int i = 0; ca_paths[i] != NULL; i++) {
        if (access(ca_paths[i], R_OK) == 0) {
            ERR_clear_error();
            if (SSL_CTX_load_verify_file(ctx, ca_paths[i]) == 1) {
                return 1;
            }
        }
    }
    return 0;
}

static int64_t aion_tls_alloc_slot(SSL_CTX* ctx, SSL* ssl, BIO* rbio, BIO* wbio, int is_server) {
    pthread_mutex_lock(&aion_tls_mu);
    int chosen = -1;
    for (int i = 0; i < AION_TLS_MAX_SLOTS; i++) {
        if (!aion_tls_tab[i].in_use) {
            chosen = i;
            break;
        }
    }
    if (chosen < 0) {
        pthread_mutex_unlock(&aion_tls_mu);
        return -1;
    }
    uint32_t gen = aion_tls_next_gen++;
    if (aion_tls_next_gen == 0) aion_tls_next_gen = 1;
    AionTlsSlot* s = &aion_tls_tab[chosen];
    memset(s, 0, sizeof(*s));
    s->in_use = 1;
    s->closing = 0;
    s->refs = 0;
    s->gen = gen;
    s->ctx = ctx;
    s->ssl = ssl;
    s->rbio = rbio;
    s->wbio = wbio;
    s->owner = pthread_self();
    s->is_server = is_server;
    s->peer_shutdown = 0;
    s->last_err[0] = '\0';
    pthread_mutex_unlock(&aion_tls_mu);
    aion_mem_track_add(4096);
    __atomic_add_fetch(&aion_live_allocs, 1, __ATOMIC_RELAXED);
    return (int64_t)((((uint64_t)gen) << 16) | (uint64_t)chosen);
}

// Creates a client TLS session.
//   use_system_roots != 0: load fixed platform CA bundle (when custom_ca_pem is empty).
//   use_system_roots == 0: require non-empty custom_ca_pem (fail closed if empty!).
//   now_sec MUST be > 0 (deterministic Clock wall time; never silently falls back to ambient OS clock).
static int64_t aion_tls_sys_client_new(AionStr host, AionStr custom_ca_pem, int64_t use_system_roots, int64_t now_sec) {
    if (!aion_tls_ensure_init()) return -1;
    if (!host.data || host.len <= 0 || host.len > 1024) return -2;
    if (now_sec <= 0) return -13;
    char host_c[1025];
    memcpy(host_c, host.data, (size_t)host.len);
    host_c[host.len] = '\0';
    if (memchr(host_c, '\0', (size_t)host.len) != NULL) return -2;

    ERR_clear_error();
    SSL_CTX* ctx = SSL_CTX_new_ex(aion_tls_libctx, NULL, TLS_client_method());
    if (!ctx) return -3;

    if (SSL_CTX_set_min_proto_version(ctx, TLS1_2_VERSION) != 1) {
        SSL_CTX_free(ctx);
        return -4;
    }
    SSL_CTX_set_options(ctx, SSL_OP_NO_TICKET | SSL_OP_NO_COMPRESSION | SSL_OP_NO_RENEGOTIATION);
    SSL_CTX_set_session_cache_mode(ctx, SSL_SESS_CACHE_OFF);
    SSL_CTX_set_verify(ctx, SSL_VERIFY_PEER, NULL);

    if (custom_ca_pem.data && custom_ca_pem.len > 0) {
        if (!aion_tls_load_ca_pem_mem(ctx, (const uint8_t*)custom_ca_pem.data, (size_t)custom_ca_pem.len)) {
            SSL_CTX_free(ctx);
            return -5;
        }
    } else if (use_system_roots != 0) {
        if (!aion_tls_load_system_cas(ctx)) {
            SSL_CTX_free(ctx);
            return -6;
        }
    } else {
        SSL_CTX_free(ctx);
        return -14;
    }

    SSL* ssl = SSL_new(ctx);
    if (!ssl) {
        SSL_CTX_free(ctx);
        return -7;
    }
    X509_VERIFY_PARAM* param = SSL_get0_param(ssl);
    if (!param) {
        SSL_free(ssl);
        SSL_CTX_free(ctx);
        return -8;
    }
    X509_VERIFY_PARAM_set_hostflags(param, X509_CHECK_FLAG_NO_PARTIAL_WILDCARDS | X509_CHECK_FLAG_NEVER_CHECK_SUBJECT);
    X509_VERIFY_PARAM_set_time(param, (time_t)now_sec);

    struct in_addr ipv4;
    struct in6_addr ipv6;
    if (inet_pton(AF_INET, host_c, &ipv4) == 1 || inet_pton(AF_INET6, host_c, &ipv6) == 1) {
        if (X509_VERIFY_PARAM_set1_ip_asc(param, host_c) != 1) {
            SSL_free(ssl);
            SSL_CTX_free(ctx);
            return -9;
        }
    } else {
        if (X509_VERIFY_PARAM_set1_host(param, host_c, strlen(host_c)) != 1) {
            SSL_free(ssl);
            SSL_CTX_free(ctx);
            return -9;
        }
        if (SSL_set_tlsext_host_name(ssl, host_c) != 1) {
            SSL_free(ssl);
            SSL_CTX_free(ctx);
            return -10;
        }
    }

    BIO* rbio = BIO_new(BIO_s_mem());
    BIO* wbio = BIO_new(BIO_s_mem());
    if (!rbio || !wbio) {
        if (rbio) BIO_free(rbio);
        if (wbio) BIO_free(wbio);
        SSL_free(ssl);
        SSL_CTX_free(ctx);
        return -11;
    }
    BIO_set_mem_eof_return(rbio, -1);
    BIO_set_mem_eof_return(wbio, -1);
    SSL_set_bio(ssl, rbio, wbio);
    SSL_set_connect_state(ssl);

    int64_t h = aion_tls_alloc_slot(ctx, ssl, rbio, wbio, 0);
    if (h < 0) {
        SSL_free(ssl);
        SSL_CTX_free(ctx);
        return -12;
    }
    return h;
}

static int64_t aion_tls_sys_server_new(AionStr cert_pem, AionStr key_pem) {
    if (!aion_tls_ensure_init()) return -1;
    if (!cert_pem.data || cert_pem.len <= 0 || cert_pem.len > 16 * 1024 * 1024) return -2;
    if (!key_pem.data || key_pem.len <= 0 || key_pem.len > 16 * 1024 * 1024) return -3;

    ERR_clear_error();
    SSL_CTX* ctx = SSL_CTX_new_ex(aion_tls_libctx, NULL, TLS_server_method());
    if (!ctx) return -4;

    if (SSL_CTX_set_min_proto_version(ctx, TLS1_2_VERSION) != 1) {
        SSL_CTX_free(ctx);
        return -5;
    }
    SSL_CTX_set_options(ctx, SSL_OP_NO_TICKET | SSL_OP_NO_COMPRESSION | SSL_OP_NO_RENEGOTIATION);
    SSL_CTX_set_session_cache_mode(ctx, SSL_SESS_CACHE_OFF);

    // Load certificate chain strictly from memory; reject corrupt trailing certificates.
    BIO* cbio = BIO_new_mem_buf(cert_pem.data, (int)cert_pem.len);
    if (!cbio) {
        SSL_CTX_free(ctx);
        return -6;
    }
    X509* leaf = PEM_read_bio_X509(cbio, NULL, aion_tls_no_passwd_cb, NULL);
    if (!leaf || SSL_CTX_use_certificate(ctx, leaf) != 1) {
        if (leaf) X509_free(leaf);
        BIO_free(cbio);
        SSL_CTX_free(ctx);
        return -7;
    }
    X509_free(leaf);
    for (;;) {
        ERR_clear_error();
        X509* chain = PEM_read_bio_X509(cbio, NULL, aion_tls_no_passwd_cb, NULL);
        if (!chain) {
            unsigned long e = ERR_peek_last_error();
            if (e != 0 && ERR_GET_REASON(e) != PEM_R_NO_START_LINE) {
                ERR_clear_error();
                BIO_free(cbio);
                SSL_CTX_free(ctx);
                return -8;
            }
            break;
        }
        if (SSL_CTX_add_extra_chain_cert(ctx, chain) != 1) {
            X509_free(chain);
            BIO_free(cbio);
            SSL_CTX_free(ctx);
            return -8;
        }
    }
    ERR_clear_error();
    BIO_free(cbio);

    // Copy private key into a cleansed scratch buffer so it is zeroed immediately after parse.
    size_t klen = (size_t)key_pem.len;
    unsigned char* kcopy = (unsigned char*)malloc(klen);
    if (!kcopy) {
        SSL_CTX_free(ctx);
        return -9;
    }
    memcpy(kcopy, key_pem.data, klen);
    BIO* kbio = BIO_new_mem_buf(kcopy, (int)klen);
    EVP_PKEY* pkey = NULL;
    if (kbio) {
        pkey = PEM_read_bio_PrivateKey_ex(kbio, NULL, aion_tls_no_passwd_cb, NULL, aion_tls_libctx, NULL);
        BIO_free(kbio);
    }
    OPENSSL_cleanse(kcopy, klen);
    free(kcopy);

    if (!pkey || SSL_CTX_use_PrivateKey(ctx, pkey) != 1 || SSL_CTX_check_private_key(ctx) != 1) {
        if (pkey) EVP_PKEY_free(pkey);
        SSL_CTX_free(ctx);
        return -10;
    }
    EVP_PKEY_free(pkey);

    SSL* ssl = SSL_new(ctx);
    if (!ssl) {
        SSL_CTX_free(ctx);
        return -11;
    }
    BIO* rbio = BIO_new(BIO_s_mem());
    BIO* wbio = BIO_new(BIO_s_mem());
    if (!rbio || !wbio) {
        if (rbio) BIO_free(rbio);
        if (wbio) BIO_free(wbio);
        SSL_free(ssl);
        SSL_CTX_free(ctx);
        return -12;
    }
    BIO_set_mem_eof_return(rbio, -1);
    BIO_set_mem_eof_return(wbio, -1);
    SSL_set_bio(ssl, rbio, wbio);
    SSL_set_accept_state(ssl);

    int64_t h = aion_tls_alloc_slot(ctx, ssl, rbio, wbio, 1);
    if (h < 0) {
        SSL_free(ssl);
        SSL_CTX_free(ctx);
        return -13;
    }
    return h;
}

static int64_t aion_tls_sys_feed(int64_t h, AionSliceU8 data) {
    if (!data || data->len <= 0 || !data->data) return 0;
    int not_owner = 0;
    AionTlsSlot* s = aion_tls_slot_acquire(h, &not_owner);
    if (!s) return not_owner ? -2 : -1;

    int64_t written = 0;
    while (written < data->len) {
        int chunk = (data->len - written > 65536) ? 65536 : (int)(data->len - written);
        int n = BIO_write(s->rbio, data->data + written, chunk);
        if (n <= 0) {
            aion_tls_slot_release(s);
            return -3;
        }
        written += n;
    }
    aion_tls_slot_release(s);
    return written;
}

static AionSliceU8 aion_tls_sys_drain(int64_t h) {
    AionTlsSlot* s = aion_tls_slot_acquire(h, NULL);
    if (!s) return AionSliceU8_new(0);

    size_t pending = BIO_ctrl_pending(s->wbio);
    if (pending == 0) {
        aion_tls_slot_release(s);
        return AionSliceU8_new(0);
    }
    if (pending > 16 * 1024 * 1024) pending = 16 * 1024 * 1024;
    AionSliceU8 out = AionSliceU8_new((int64_t)pending);
    int64_t got = 0;
    while ((size_t)got < pending) {
        int chunk = (pending - (size_t)got > 65536) ? 65536 : (int)(pending - (size_t)got);
        int n = BIO_read(s->wbio, out->data + got, chunk);
        if (n <= 0) break;
        got += n;
    }
    out->len = got;
    aion_tls_slot_release(s);
    return out;
}

// Returns: 0 = handshake complete, 1 = WANT_READ, 2 = WANT_WRITE, <0 = error.
static int64_t aion_tls_sys_handshake(int64_t h) {
    int not_owner = 0;
    AionTlsSlot* s = aion_tls_slot_acquire(h, &not_owner);
    if (!s) return not_owner ? -2 : -1;

    ERR_clear_error();
    int r = SSL_do_handshake(s->ssl);
    if (r == 1) {
        aion_tls_slot_release(s);
        return 0;
    }
    int err = SSL_get_error(s->ssl, r);
    if (err == SSL_ERROR_WANT_READ) {
        aion_tls_slot_release(s);
        return 1;
    }
    if (err == SSL_ERROR_WANT_WRITE) {
        aion_tls_slot_release(s);
        return 2;
    }

    long vr = SSL_get_verify_result(s->ssl);
    pthread_mutex_lock(&aion_tls_mu);
    if (vr != X509_V_OK) {
        snprintf(s->last_err, sizeof(s->last_err), "certificate verify failed: %s", X509_verify_cert_error_string(vr));
        ERR_clear_error();
    } else {
        aion_tls_capture_err(s->last_err, sizeof(s->last_err), "TLS handshake failed");
    }
    pthread_mutex_unlock(&aion_tls_mu);
    aion_tls_slot_release(s);
    return -3;
}

// Tagged read result:
//   [0]      = clean TLS EOF (SSL_RECEIVED_SHUTDOWN)
//   [1]      = WANT_READ (feed more ciphertext)
//   [2]      = WANT_WRITE (drain wbio)
//   [3]      = error (see tls_last_err)
//   [4, ...] = plaintext bytes
static AionSliceU8 aion_tls_sys_read(int64_t h, int64_t max_bytes) {
    if (max_bytes <= 0) {
        AionSliceU8 res = AionSliceU8_new(1);
        res->data[0] = 4;
        return res;
    }
    if (max_bytes > 1024 * 1024) max_bytes = 1024 * 1024;

    AionTlsSlot* s = aion_tls_slot_acquire(h, NULL);
    if (!s) {
        AionSliceU8 err_res = AionSliceU8_new(1);
        err_res->data[0] = 3;
        return err_res;
    }

    AionSliceU8 out = AionSliceU8_new(max_bytes + 1);
    ERR_clear_error();
    int n = SSL_read(s->ssl, out->data + 1, (int)max_bytes);
    if (n > 0) {
        out->data[0] = 4;
        out->len = (int64_t)n + 1;
        aion_tls_slot_release(s);
        return out;
    }
    int err = SSL_get_error(s->ssl, n);
    out->len = 1;
    if (err == SSL_ERROR_WANT_READ) {
        out->data[0] = 1;
        aion_tls_slot_release(s);
        return out;
    }
    if (err == SSL_ERROR_WANT_WRITE) {
        out->data[0] = 2;
        aion_tls_slot_release(s);
        return out;
    }
    if (err == SSL_ERROR_ZERO_RETURN && (SSL_get_shutdown(s->ssl) & SSL_RECEIVED_SHUTDOWN) != 0) {
        pthread_mutex_lock(&aion_tls_mu);
        s->peer_shutdown = 1;
        pthread_mutex_unlock(&aion_tls_mu);
        out->data[0] = 0;
        aion_tls_slot_release(s);
        return out;
    }
    pthread_mutex_lock(&aion_tls_mu);
    aion_tls_capture_err(s->last_err, sizeof(s->last_err), "TLS read failed");
    pthread_mutex_unlock(&aion_tls_mu);
    out->data[0] = 3;
    aion_tls_slot_release(s);
    return out;
}

// Returns: >0 bytes accepted, 0 empty, -1 WANT_READ, -2 WANT_WRITE, -3 error.
static int64_t aion_tls_sys_write(int64_t h, AionSliceU8 data) {
    if (!data || data->len <= 0 || !data->data) return 0;
    AionTlsSlot* s = aion_tls_slot_acquire(h, NULL);
    if (!s) return -3;

    int chunk = (data->len > 65536) ? 65536 : (int)data->len;
    ERR_clear_error();
    int n = SSL_write(s->ssl, data->data, chunk);
    if (n > 0) {
        aion_tls_slot_release(s);
        return (int64_t)n;
    }
    int err = SSL_get_error(s->ssl, n);
    if (err == SSL_ERROR_WANT_READ) {
        aion_tls_slot_release(s);
        return -1;
    }
    if (err == SSL_ERROR_WANT_WRITE) {
        aion_tls_slot_release(s);
        return -2;
    }
    pthread_mutex_lock(&aion_tls_mu);
    aion_tls_capture_err(s->last_err, sizeof(s->last_err), "TLS write failed");
    pthread_mutex_unlock(&aion_tls_mu);
    aion_tls_slot_release(s);
    return -3;
}

// Returns: 0 = shutdown complete/sent, 1 = WANT_READ, 2 = WANT_WRITE, <0 = error.
static int64_t aion_tls_sys_shutdown(int64_t h) {
    AionTlsSlot* s = aion_tls_slot_acquire(h, NULL);
    if (!s) return -1;

    ERR_clear_error();
    int r = SSL_shutdown(s->ssl);
    int64_t rc = -2;
    if (r >= 0) {
        rc = 0;
    } else {
        int err = SSL_get_error(s->ssl, r);
        if (err == SSL_ERROR_WANT_READ) rc = 1;
        else if (err == SSL_ERROR_WANT_WRITE) rc = 2;
    }
    aion_tls_slot_release(s);
    return rc;
}

static int64_t aion_tls_sys_pending(int64_t h) {
    AionTlsSlot* s = aion_tls_slot_acquire(h, NULL);
    if (!s) return 0;
    int64_t p = (int64_t)SSL_pending(s->ssl) + (int64_t)BIO_ctrl_pending(s->rbio);
    aion_tls_slot_release(s);
    return p;
}

static AionStr aion_tls_sys_last_err(int64_t h) {
    char buf[256];
    buf[0] = '\0';
    pthread_mutex_lock(&aion_tls_mu);
    int idx = 0;
    uint32_t gen = 0;
    if (aion_tls_decode_handle(h, &idx, &gen)) {
        AionTlsSlot* s = &aion_tls_tab[idx];
        if (s->in_use && s->gen == gen) {
            snprintf(buf, sizeof(buf), "%s", s->last_err);
        }
    }
    if (buf[0] == '\0' && aion_tls_init_err[0]) {
        snprintf(buf, sizeof(buf), "%s", aion_tls_init_err);
    }
    pthread_mutex_unlock(&aion_tls_mu);
    return aion_tls_str_copy_cstr(buf);
}

// Refcounted delayed free: marks slot closing immediately; if an in-flight SSL call holds
// a ref on the owner thread, actual SSL_free/SSL_CTX_free defers until that call releases
// its ref, preventing any cross-thread UAF.
static int64_t aion_tls_sys_free(int64_t h) {
    SSL* ssl_to_free = NULL;
    SSL_CTX* ctx_to_free = NULL;
    pthread_mutex_lock(&aion_tls_mu);
    AionTlsSlot* s = aion_tls_get_slot_locked(h);
    if (!s) {
        pthread_mutex_unlock(&aion_tls_mu);
        return 0;
    }
    s->closing = 1;
    if (s->refs == 0) {
        ssl_to_free = s->ssl;
        ctx_to_free = s->ctx;
        s->in_use = 0;
        s->closing = 0;
        s->gen = 0;
        s->ssl = NULL;
        s->ctx = NULL;
        s->rbio = NULL;
        s->wbio = NULL;
        s->last_err[0] = '\0';
    }
    pthread_mutex_unlock(&aion_tls_mu);

    if (ssl_to_free || ctx_to_free) {
        aion_tls_destroy_slot_resources(ssl_to_free, ctx_to_free);
    }
    return 1;
}

static AionStr aion_tls_sys_version(void) {
    const char* v = OpenSSL_version(OPENSSL_VERSION);
    return aion_tls_str_copy_cstr(v ? v : "OpenSSL");
}
`
