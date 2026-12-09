package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
)

func localIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate()
}

func dialLocal(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, address := range addresses {
		if !localIP(address.IP) {
			continue
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(address.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("no reachable local probe address")
}

func probeHealthy(ctx context.Context, target *url.URL) bool {
	if target.Scheme == "tcp" {
		conn, err := dialLocal(ctx, "tcp", target.Host)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}

	transport := &http.Transport{DialContext: dialLocal, DisableKeepAlives: true}
	client := &http.Client{Transport: transport, CheckRedirect: rejectRedirect}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}
