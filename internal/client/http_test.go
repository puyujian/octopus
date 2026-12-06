package client

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

func resetClientCachesForTest() {
	CloseIdleConnections()
	clientLock.Lock()
	systemDirectClient = nil
	systemDirectWSClient = nil
	systemProxyClient = nil
	systemProxyWSClient = nil
	systemProxyURL = ""
	clientLock.Unlock()

	customProxyMu.Lock()
	customProxyMap = make(map[proxyCacheKey]*list.Element)
	customProxyOrder.Init()
	customProxyCap = customProxyCacheCapacity
	customProxyMu.Unlock()
}

func TestCustomProxyCacheReuseVariantsAndTransportTuning(t *testing.T) {
	resetClientCachesForTest()
	t.Cleanup(resetClientCachesForTest)

	c1, err := GetHTTPClientCustomProxy("http://127.0.0.1:18080")
	if err != nil {
		t.Fatalf("GetHTTPClientCustomProxy failed: %v", err)
	}
	c2, err := GetHTTPClientCustomProxy("http://127.0.0.1:18080")
	if err != nil {
		t.Fatalf("second GetHTTPClientCustomProxy failed: %v", err)
	}
	if c1 != c2 {
		t.Fatalf("expected same cached *http.Client for identical proxyURL")
	}

	ws1, err := GetWSHTTPClientCustomProxy("http://127.0.0.1:18080")
	if err != nil {
		t.Fatalf("GetWSHTTPClientCustomProxy failed: %v", err)
	}
	ws2, err := GetWSHTTPClientCustomProxy("http://127.0.0.1:18080")
	if err != nil {
		t.Fatalf("second GetWSHTTPClientCustomProxy failed: %v", err)
	}
	if ws1 != ws2 {
		t.Fatalf("expected same cached WS *http.Client for identical proxyURL")
	}
	if ws1 == c1 {
		t.Fatalf("expected distinct HTTP and WS client variants")
	}

	trHTTP := c1.Transport.(*http.Transport)
	trWS := ws1.Transport.(*http.Transport)
	if trHTTP.MaxIdleConns != defaultMaxIdleConns || trHTTP.MaxIdleConnsPerHost != defaultMaxIdleConnsPerHost {
		t.Fatalf("unexpected HTTP transport tuning: MaxIdleConns=%d MaxIdleConnsPerHost=%d", trHTTP.MaxIdleConns, trHTTP.MaxIdleConnsPerHost)
	}
	if trHTTP.DisableCompression {
		t.Fatalf("expected HTTP transport DisableCompression=false")
	}
	if !trWS.DisableCompression {
		t.Fatalf("expected WS transport DisableCompression=true")
	}
}

func TestCustomProxyLRUEvictionAndConcurrency(t *testing.T) {
	resetClientCachesForTest()
	t.Cleanup(resetClientCachesForTest)

	customProxyMu.Lock()
	customProxyCap = 4
	customProxyMu.Unlock()

	first, err := GetHTTPClientCustomProxy("http://127.0.0.1:20001")
	if err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 5; i++ {
		if _, err := GetHTTPClientCustomProxy(fmt.Sprintf("http://127.0.0.1:%d", 20000+i)); err != nil {
			t.Fatal(err)
		}
	}

	customProxyMu.Lock()
	gotLen := customProxyOrder.Len()
	customProxyMu.Unlock()
	if gotLen != 4 {
		t.Fatalf("expected LRU cache len 4, got %d", gotLen)
	}

	// First entry should have been evicted so fetching it again allocates a fresh client.
	recreated, err := GetHTTPClientCustomProxy("http://127.0.0.1:20001")
	if err != nil {
		t.Fatal(err)
	}
	if recreated == first {
		t.Fatalf("expected evicted proxy URL to create a new client")
	}

	// Concurrent access must be race-free.
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			proxyURL := fmt.Sprintf("http://127.0.0.1:%d", 21000+(idx%6))
			if _, err := GetHTTPClientCustomProxy(proxyURL); err != nil {
				t.Errorf("concurrent GetHTTPClientCustomProxy failed: %v", err)
			}
			if _, err := GetWSHTTPClientCustomProxy(proxyURL); err != nil {
				t.Errorf("concurrent GetWSHTTPClientCustomProxy failed: %v", err)
			}
		}(i)
	}
	wg.Wait()
}

func TestSOCKS5DialRespectsContextCancellation(t *testing.T) {
	resetClientCachesForTest()
	t.Cleanup(resetClientCachesForTest)

	// Start a local TCP listener that accepts connections and stalls without completing SOCKS5 handshake.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				time.Sleep(5 * time.Second)
			}(conn)
		}
	}()

	c, err := GetHTTPClientCustomProxy("socks5://" + ln.Addr().String())
	if err != nil {
		t.Fatalf("GetHTTPClientCustomProxy socks5 failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	_, err = c.Do(req)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected canceled/timeout error, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context deadline/cancel error, got: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("SOCKS5 dial ignored context timeout, took %v", elapsed)
	}
}
