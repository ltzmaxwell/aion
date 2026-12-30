// Compiled TLS 1.3 HTTP/1.1 keep-alive load driver & PKI generator for
// `benchmarks/08_live_https_sqlite/`.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type workloadStats struct {
	Requests int     `json:"requests"`
	Errors   int64   `json:"errors"`
	ElapsedS float64 `json:"elapsed_s"`
	QPS      float64 `json:"qps"`
	P50Ms    float64 `json:"p50_ms"`
	P95Ms    float64 `json:"p95_ms"`
	P99Ms    float64 `json:"p99_ms"`
}

type benchOutput struct {
	Read         workloadStats  `json:"read"`
	Write        workloadStats  `json:"write"`
	CheckpointMs float64        `json:"checkpoint_ms,omitempty"`
	Batch        *workloadStats `json:"batch,omitempty"`
	BatchSize    int            `json:"batch_size,omitempty"`
	Audit        struct {
		TotalSupply int64  `json:"total_supply"`
		Transfers   int64  `json:"transfers"`
		Integrity   string `json:"integrity"`
	} `json:"audit"`
}

func genPKI(dir string) error {
	now := time.Now().UTC().Truncate(time.Second)
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Aion Bench CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(48 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return err
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost", "bench.aion.test"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.pem"), caPEM, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}
	return nil
}

func doReq(client *http.Client, method, url, token, body string) (int, []byte, error) {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		return 0, nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, rerr := io.ReadAll(resp.Body)
	return resp.StatusCode, b, rerr
}

func pct(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func runWorkload(client *http.Client, concurrency, totalReqs int, fn func(workerID, seq int) error) workloadStats {
	perWorker := totalReqs / concurrency
	actualTotal := perWorker * concurrency
	latSlices := make([][]float64, concurrency)
	var errs atomic.Int64
	var wg sync.WaitGroup

	start := time.Now()
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			lats := make([]float64, 0, perWorker)
			for i := 0; i < perWorker; i++ {
				t0 := time.Now()
				if err := fn(wid, i); err != nil {
					errs.Add(1)
				}
				lats = append(lats, float64(time.Since(t0).Microseconds())/1000.0)
			}
			latSlices[wid] = lats
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start).Seconds()

	all := make([]float64, 0, actualTotal)
	for _, s := range latSlices {
		all = append(all, s...)
	}
	sort.Float64s(all)
	qps := 0.0
	if elapsed > 0 {
		qps = float64(actualTotal) / elapsed
	}
	return workloadStats{
		Requests: actualTotal,
		Errors:   errs.Load(),
		ElapsedS: elapsed,
		QPS:      qps,
		P50Ms:    pct(all, 0.50),
		P95Ms:    pct(all, 0.95),
		P99Ms:    pct(all, 0.99),
	}
}

func main() {
	genDir := flag.String("gen-pki", "", "generate self-signed CA + leaf cert/key in dir")
	port := flag.Int("port", 0, "HTTPS server port")
	caFile := flag.String("ca", "", "CA PEM path")
	token := flag.String("token", "", "Bearer API token")
	readReqs := flag.Int("reads", 1000, "read-heavy request count")
	writeReqs := flag.Int("writes", 200, "write-heavy request count")
	conc := flag.Int("concurrency", 4, "concurrent keep-alive workers")
	doCheckpoint := flag.Bool("checkpoint", false, "run timed POST /checkpoint (TRUNCATE) after writes")
	batches := flag.Int("batches", 0, "optional batched-transaction request count")
	batchSize := flag.Int("batch-size", 50, "transfers per batched transaction")
	flag.Parse()

	if *genDir != "" {
		if err := genPKI(*genDir); err != nil {
			fmt.Fprintf(os.Stderr, "gen-pki failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	caPEM, err := os.ReadFile(*caFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read ca: %v\n", err)
		os.Exit(1)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		fmt.Fprintln(os.Stderr, "bad CA PEM")
		os.Exit(1)
	}
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				ServerName: "bench.aion.test",
				MinVersion: tls.VersionTLS13,
			},
			MaxIdleConns:        *conc * 2,
			MaxIdleConnsPerHost: *conc * 2,
		},
		Timeout: 15 * time.Second,
	}
	base := fmt.Sprintf("https://127.0.0.1:%d", *port)

	// Seed accounts + warm TLS keep-alive connections.
	for _, body := range []string{`{"name":"alice","balance":10000000}`, `{"name":"bob","balance":1000000}`} {
		st, raw, err := doReq(client, "POST", base+"/accounts", *token, body)
		if err != nil || st != 201 {
			fmt.Fprintf(os.Stderr, "seed account failed: st=%d err=%v body=%s\n", st, err, string(raw))
			os.Exit(1)
		}
	}
	// Warm up ALL `conc` TLS 1.3 keep-alive connections in parallel so zero TLS handshakes
	// leak into the timed read workload.
	var warmWG sync.WaitGroup
	var warmErr atomic.Int64
	for w := 0; w < *conc; w++ {
		warmWG.Add(1)
		go func() {
			defer warmWG.Done()
			for i := 0; i < 4; i++ {
				st, _, err := doReq(client, "GET", base+"/accounts/alice", *token, "")
				if err != nil || st != 200 {
					warmErr.Add(1)
					return
				}
			}
		}()
	}
	warmWG.Wait()
	if warmErr.Load() != 0 {
		fmt.Fprintf(os.Stderr, "parallel warmup failed (%d errors)\n", warmErr.Load())
		os.Exit(1)
	}

	// 1. Read-heavy workload: GET /accounts/alice
	readStats := runWorkload(client, *conc, *readReqs, func(wid, seq int) error {
		st, _, err := doReq(client, "GET", base+"/accounts/alice", *token, "")
		if err != nil || st != 200 {
			return fmt.Errorf("read st=%d err=%v", st, err)
		}
		return nil
	})

	// 2. Write-heavy workload: POST /transfer
	writeStats := runWorkload(client, *conc, *writeReqs, func(wid, seq int) error {
		body := fmt.Sprintf(`{"idempotency_key":"bench-w%d-s%d","from":"alice","to":"bob","amount":100,"fee_bps":100}`, wid, seq)
		st, _, err := doReq(client, "POST", base+"/transfer", *token, body)
		if err != nil || st != 200 {
			return fmt.Errorf("write st=%d err=%v", st, err)
		}
		return nil
	})

	// 2b. Optional timed final TRUNCATE checkpoint (WAL modes)
	var ckptMs float64
	if *doCheckpoint {
		t0 := time.Now()
		st, rawCk, err := doReq(client, "POST", base+"/checkpoint", *token, "")
		ckptMs = float64(time.Since(t0).Microseconds()) / 1000.0
		if err != nil || st != 200 {
			fmt.Fprintf(os.Stderr, "checkpoint failed: st=%d err=%v body=%s\n", st, err, string(rawCk))
			os.Exit(1)
		}
	}

	// 2c. Optional batched-transaction workload: POST /transfers/batch
	var batchStats *workloadStats
	var expectedBatchRows int64
	if *batches > 0 && *batchSize > 0 {
		bs := runWorkload(client, *conc, *batches, func(wid, seq int) error {
			body := fmt.Sprintf(`{"batch_id":"batch-w%d-s%d","from":"alice","to":"bob","amount":10,"fee_bps":100,"count":%d}`, wid, seq, *batchSize)
			st, _, err := doReq(client, "POST", base+"/transfers/batch", *token, body)
			if err != nil || st != 200 {
				return fmt.Errorf("batch st=%d err=%v", st, err)
			}
			return nil
		})
		batchStats = &bs
		expectedBatchRows = int64(bs.Requests) * int64(*batchSize)
		if *doCheckpoint {
			st, rawCk, err := doReq(client, "POST", base+"/checkpoint", *token, "")
			if err != nil || st != 200 {
				fmt.Fprintf(os.Stderr, "post-batch checkpoint failed: st=%d err=%v body=%s\n", st, err, string(rawCk))
				os.Exit(1)
			}
		}
	}

	// 3. Audit conservation & integrity
	st, rawAudit, err := doReq(client, "GET", base+"/audit", *token, "")
	if err != nil || st != 200 {
		fmt.Fprintf(os.Stderr, "audit failed: st=%d err=%v body=%s\n", st, err, string(rawAudit))
		os.Exit(1)
	}
	var out benchOutput
	out.Read = readStats
	out.Write = writeStats
	out.CheckpointMs = ckptMs
	out.Batch = batchStats
	if batchStats != nil {
		out.BatchSize = *batchSize
	}
	if err := json.Unmarshal(rawAudit, &out.Audit); err != nil {
		fmt.Fprintf(os.Stderr, "unmarshal audit: %v\n", err)
		os.Exit(1)
	}
	expectedTransfers := int64(writeStats.Requests) + expectedBatchRows
	if out.Audit.TotalSupply != 11000000 || out.Audit.Integrity != "ok" || out.Audit.Transfers != expectedTransfers {
		fmt.Fprintf(os.Stderr, "conservation/integrity failed: got=%+v want_transfers=%d\n", out.Audit, expectedTransfers)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
