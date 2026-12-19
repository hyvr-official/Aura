package sites

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const checkConcurrency = 5
const checkTimeout = 4 * time.Second
const maxRedirects = 5
const maxDetailLength = 300

func CheckAll(list []Site) {
	client, transport := newCheckClient()
	defer transport.CloseIdleConnections()
	jobs := make(chan int)
	var wg sync.WaitGroup
	for i := 0; i < checkConcurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				list[index] = checkSite(list[index], client)
			}
		}()
	}
	for i := range list {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
}

func CheckSite(site Site) Site {
	client, transport := newCheckClient()
	defer transport.CloseIdleConnections()
	return checkSite(site, client)
}

func newCheckClient() (*http.Client, *http.Transport) {
	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   checkTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          20,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   checkTimeout,
		ResponseHeaderTimeout: checkTimeout,
		ExpectContinueTimeout: time.Second,
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	return client, transport
}

func checkSite(site Site, client *http.Client) Site {
	site.LastChecked = time.Now()
	site.HTTPStatus = 0
	site.ResponseMS = 0
	site.TLS = nil
	site.ReachabilityDetail = ""
	if site.Wildcard {
		site.Reachability = "unknown"
		site.ReachabilityDetail = "Wildcard routes cannot be checked directly."
		return site
	}
	scheme := site.Scheme
	if scheme != "http" {
		scheme = "https"
	}
	target := scheme + "://" + site.Hostname + "/"
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		site.Reachability = "unknown"
		site.ReachabilityDetail = cleanDetail(err.Error())
		return site
	}
	req.Header.Set("User-Agent", "Aura-Sites/1.0")
	req.Header.Set("Accept", "*/*")
	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		site.ResponseMS = elapsed
		switch {
		case isTimeoutError(err):
			site.Reachability = "timeout"
			site.ReachabilityDetail = "Request timed out after " + checkTimeout.String() + "."
		case isTLSError(err):
			site.Reachability = "tls_error"
			site.ReachabilityDetail = cleanDetail(err.Error())
		default:
			site.Reachability = "offline"
			site.ReachabilityDetail = cleanDetail(err.Error())
		}
		return site
	}
	resp.Body.Close()
	site.Reachability = "online"
	site.HTTPStatus = resp.StatusCode
	site.ResponseMS = elapsed
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		leaf := resp.TLS.PeerCertificates[0]
		issuer := strings.TrimSpace(leaf.Issuer.CommonName)
		if issuer == "" && len(leaf.Issuer.Organization) > 0 {
			issuer = leaf.Issuer.Organization[0]
		}
		if issuer == "" {
			issuer = leaf.Issuer.String()
		}
		site.TLS = &TLSInfo{
			Issuer:       issuer,
			ExpiresAt:    leaf.NotAfter,
			DaysToExpiry: int(time.Until(leaf.NotAfter).Hours() / 24),
		}
	}
	return site
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Timeout() {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "timeout") || strings.Contains(strings.ToLower(err.Error()), "deadline exceeded")
}

func isTLSError(err error) bool {
	var unknownAuthority x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthority) {
		return true
	}
	var hostnameError x509.HostnameError
	if errors.As(err, &hostnameError) {
		return true
	}
	var certificateInvalid x509.CertificateInvalidError
	if errors.As(err, &certificateInvalid) {
		return true
	}
	var recordHeader tls.RecordHeaderError
	if errors.As(err, &recordHeader) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "x509:") || strings.Contains(message, "tls:") || strings.Contains(message, "certificate")
}

func cleanDetail(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	if len(message) > maxDetailLength {
		message = message[:maxDetailLength] + "..."
	}
	return message
}
