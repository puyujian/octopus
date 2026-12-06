package client

import (
	"container/list"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"golang.org/x/net/proxy"
)

const (
	defaultMaxIdleConns        = 256
	defaultMaxIdleConnsPerHost = 64
	defaultIdleConnTimeout     = 90 * time.Second
	defaultTLSHandshakeTimeout = 10 * time.Second
	defaultDialTimeout         = 30 * time.Second
	defaultDialKeepAlive       = 30 * time.Second
	customProxyCacheCapacity   = 64
)

type proxyCacheKey struct {
	proxyURL           string
	disableCompression bool
}

type proxyCacheEntry struct {
	key    proxyCacheKey
	client *http.Client
}

var (
	systemDirectClient   *http.Client
	systemDirectWSClient *http.Client
	systemProxyClient    *http.Client
	systemProxyWSClient  *http.Client
	systemProxyURL       string
	clientLock           sync.RWMutex

	customProxyMu    sync.Mutex
	customProxyMap   = make(map[proxyCacheKey]*list.Element)
	customProxyOrder = list.New()
	customProxyCap   = customProxyCacheCapacity
)

// GetHTTPClientSystemProxy returns a cached http.Client for standard HTTP requests.
// - useProxy=false: bypass proxy
// - useProxy=true: use proxy settings from system/app settings (setting key: proxy_url)
func GetHTTPClientSystemProxy(useProxy bool) (*http.Client, error) {
	return getSystemHTTPClient(useProxy, false)
}

// GetWSHTTPClientSystemProxy returns a cached http.Client with DisableCompression=true
// suitable for upstream WebSocket handshakes without per-dial Transport cloning.
func GetWSHTTPClientSystemProxy(useProxy bool) (*http.Client, error) {
	return getSystemHTTPClient(useProxy, true)
}

func getSystemHTTPClient(useProxy bool, disableCompression bool) (*http.Client, error) {
	if useProxy {
		currentProxyURL, err := op.SettingGetString(model.SettingKeyProxyURL)
		if err != nil {
			return nil, err
		}
		if currentProxyURL == "" {
			return nil, fmt.Errorf("proxy url is empty")
		}

		clientLock.RLock()
		if systemProxyURL == currentProxyURL {
			cached := systemProxyClient
			if disableCompression {
				cached = systemProxyWSClient
			}
			if cached != nil {
				clientLock.RUnlock()
				return cached, nil
			}
		}
		clientLock.RUnlock()

		var evicted []*http.Client
		clientLock.Lock()
		if systemProxyURL != currentProxyURL {
			if systemProxyClient != nil {
				evicted = append(evicted, systemProxyClient)
				systemProxyClient = nil
			}
			if systemProxyWSClient != nil {
				evicted = append(evicted, systemProxyWSClient)
				systemProxyWSClient = nil
			}
			systemProxyURL = currentProxyURL
		}

		target := &systemProxyClient
		if disableCompression {
			target = &systemProxyWSClient
		}
		if *target != nil {
			res := *target
			clientLock.Unlock()
			closeClientsIdle(evicted)
			return res, nil
		}

		created, err := newHTTPClientCustomProxy(currentProxyURL, disableCompression)
		if err != nil {
			clientLock.Unlock()
			closeClientsIdle(evicted)
			return nil, err
		}
		*target = created
		clientLock.Unlock()
		closeClientsIdle(evicted)
		return created, nil
	}

	clientLock.RLock()
	cached := systemDirectClient
	if disableCompression {
		cached = systemDirectWSClient
	}
	if cached != nil {
		clientLock.RUnlock()
		return cached, nil
	}
	clientLock.RUnlock()

	clientLock.Lock()
	defer clientLock.Unlock()

	target := &systemDirectClient
	if disableCompression {
		target = &systemDirectWSClient
	}
	if *target != nil {
		return *target, nil
	}
	created, err := newHTTPClientNoProxy(disableCompression)
	if err != nil {
		return nil, err
	}
	*target = created
	return created, nil
}

// GetHTTPClientCustomProxy returns a cached http.Client for the given proxyURL
// using a bounded LRU cache so TCP/TLS connections are reused without leaking transports.
// proxyURL supports: http, https, socks, socks5
func GetHTTPClientCustomProxy(proxyURL string) (*http.Client, error) {
	return getCustomProxyHTTPClient(proxyURL, false)
}

// GetWSHTTPClientCustomProxy returns a cached http.Client with DisableCompression=true
// for WebSocket handshakes through the given proxyURL.
func GetWSHTTPClientCustomProxy(proxyURL string) (*http.Client, error) {
	return getCustomProxyHTTPClient(proxyURL, true)
}

func getCustomProxyHTTPClient(proxyURL string, disableCompression bool) (*http.Client, error) {
	if proxyURL == "" {
		return nil, fmt.Errorf("proxy url is empty")
	}

	key := proxyCacheKey{
		proxyURL:           proxyURL,
		disableCompression: disableCompression,
	}

	customProxyMu.Lock()
	if elem, ok := customProxyMap[key]; ok {
		customProxyOrder.MoveToFront(elem)
		cached := elem.Value.(*proxyCacheEntry).client
		customProxyMu.Unlock()
		return cached, nil
	}
	customProxyMu.Unlock()

	created, err := newHTTPClientCustomProxy(proxyURL, disableCompression)
	if err != nil {
		return nil, err
	}

	var evicted []*http.Client
	customProxyMu.Lock()
	if elem, ok := customProxyMap[key]; ok {
		customProxyOrder.MoveToFront(elem)
		cached := elem.Value.(*proxyCacheEntry).client
		customProxyMu.Unlock()
		created.CloseIdleConnections()
		return cached, nil
	}

	entry := &proxyCacheEntry{key: key, client: created}
	elem := customProxyOrder.PushFront(entry)
	customProxyMap[key] = elem

	capLimit := customProxyCap
	if capLimit < 1 {
		capLimit = customProxyCacheCapacity
	}
	for customProxyOrder.Len() > capLimit {
		back := customProxyOrder.Back()
		if back == nil {
			break
		}
		removed := customProxyOrder.Remove(back).(*proxyCacheEntry)
		delete(customProxyMap, removed.key)
		if removed.client != nil {
			evicted = append(evicted, removed.client)
		}
	}
	customProxyMu.Unlock()

	closeClientsIdle(evicted)
	return created, nil
}

// CloseIdleConnections closes idle connections on all cached HTTP/WS clients.
func CloseIdleConnections() {
	var all []*http.Client

	clientLock.RLock()
	for _, c := range []*http.Client{systemDirectClient, systemDirectWSClient, systemProxyClient, systemProxyWSClient} {
		if c != nil {
			all = append(all, c)
		}
	}
	clientLock.RUnlock()

	customProxyMu.Lock()
	for elem := customProxyOrder.Front(); elem != nil; elem = elem.Next() {
		if entry, ok := elem.Value.(*proxyCacheEntry); ok && entry.client != nil {
			all = append(all, entry.client)
		}
	}
	customProxyMu.Unlock()

	closeClientsIdle(all)
}

func closeClientsIdle(clients []*http.Client) {
	for _, c := range clients {
		if c != nil {
			c.CloseIdleConnections()
		}
	}
}

func clonedDefaultTransport(disableCompression bool) (*http.Transport, error) {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("default transport is not *http.Transport")
	}
	cloned := transport.Clone()
	cloned.MaxIdleConns = defaultMaxIdleConns
	cloned.MaxIdleConnsPerHost = defaultMaxIdleConnsPerHost
	cloned.IdleConnTimeout = defaultIdleConnTimeout
	cloned.TLSHandshakeTimeout = defaultTLSHandshakeTimeout
	cloned.DisableCompression = disableCompression
	return cloned, nil
}

func newHTTPClientNoProxy(disableCompression bool) (*http.Client, error) {
	cloned, err := clonedDefaultTransport(disableCompression)
	if err != nil {
		return nil, err
	}
	cloned.Proxy = nil
	return &http.Client{Transport: cloned}, nil
}

func newHTTPClientCustomProxy(proxyURLStr string, disableCompression bool) (*http.Client, error) {
	cloned, err := clonedDefaultTransport(disableCompression)
	if err != nil {
		return nil, err
	}

	proxyURL, err := url.Parse(proxyURLStr)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy url: %w", err)
	}

	switch proxyURL.Scheme {
	case "http", "https":
		cloned.Proxy = http.ProxyURL(proxyURL)
	case "socks", "socks5":
		forward := &net.Dialer{
			Timeout:   defaultDialTimeout,
			KeepAlive: defaultDialKeepAlive,
		}
		socksDialer, err := proxy.FromURL(proxyURL, forward)
		if err != nil {
			return nil, fmt.Errorf("invalid socks proxy: %w", err)
		}
		cloned.Proxy = nil
		if contextDialer, ok := socksDialer.(proxy.ContextDialer); ok {
			cloned.DialContext = contextDialer.DialContext
		} else {
			cloned.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return socksDialer.Dial(network, addr)
			}
		}
	default:
		return nil, fmt.Errorf("unsupported proxy scheme: %s", proxyURL.Scheme)
	}

	return &http.Client{Transport: cloned}, nil
}
