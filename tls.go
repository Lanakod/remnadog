package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

func (w *watchdog) tlsCheck(ctx context.Context) result {
	return w.tlsCheckWithRoots(ctx, nil)
}

func (w *watchdog) tlsCheckWithRoots(ctx context.Context, roots *x509.CertPool) result {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	d := tls.Dialer{NetDialer: &net.Dialer{}, Config: &tls.Config{ServerName: w.sni, RootCAs: roots}}
	c, e := d.DialContext(ctx, "tcp", w.tlsAddr)
	if e != nil {
		var inv x509.CertificateInvalidError
		var verify *tls.CertificateVerificationError
		if errors.As(e, &verify) && len(verify.UnverifiedCertificates) > 0 {
			leaf := verify.UnverifiedCertificates[0]
			if time.Now().After(leaf.NotAfter) {
				return w.certificate(leaf, time.Now())
			}
			if leaf.VerifyHostname(w.sni) != nil {
				return result{bad, "hostname", "Имя сертификата не соответствует SNI"}
			}
		}
		switch {
		case errors.As(e, &inv) && inv.Reason == x509.Expired && time.Now().After(inv.Cert.NotAfter):
			return result{bad, "expired", fmt.Sprintf("Сертификат истёк %s SHA256=%x", inv.Cert.NotAfter, sha256.Sum256(inv.Cert.Raw))}

		}
		return result{bad, "", "Ошибка TCP, TLS или проверки цепочки"}
	}
	defer c.Close()
	return w.certificate(c.(*tls.Conn).ConnectionState().PeerCertificates[0], time.Now())
}

func (w *watchdog) certificate(cert *x509.Certificate, now time.Time) result {
	fp := sha256.Sum256(cert.Raw)
	v := result{ok, "", fmt.Sprintf("До %s SHA256=%x", cert.NotAfter.UTC(), fp)}
	for _, n := range w.days {
		if cert.NotAfter.Sub(now) <= time.Duration(n)*24*time.Hour {
			v.level = warn
			v.key = fmt.Sprint(n)
		}
	}
	if v.level == warn {
		v.detail += "\nОсталось дней ≤ " + v.key
	}
	if !now.Before(cert.NotAfter) {
		v.level = bad
		v.key = "expired"
		v.detail += "\nСертификат истёк"
	}
	if w.cert != "" {
		var block *pem.Block
		if f, e := os.Open(w.cert); e == nil {
			defer f.Close()
			b, _ := io.ReadAll(io.LimitReader(f, 256<<10))
			block, _ = pem.Decode(b)
		}
		if block == nil || block.Type != "CERTIFICATE" || sha256.Sum256(block.Bytes) != fp {
			if v.level == ok {
				v.level = warn
			}
			v.key += "/disk"
			if block == nil || block.Type != "CERTIFICATE" {
				v.detail += "\nЛокальный fullchain недоступен или повреждён"
			} else {
				v.detail += fmt.Sprintf("\nСертификаты отличаются, на диске SHA256=%x", sha256.Sum256(block.Bytes))
			}
		}
	}
	return v
}
