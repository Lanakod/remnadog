package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

// Linux exposes unconnected UDP sockets in the current network namespace.
func udpBound(port int) result {
	suffix := fmt.Sprintf(":%04X", port)
	incomplete := false
	for _, path := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		f, e := os.Open(path)
		if e != nil {
			incomplete = true
			continue
		}
		input := &io.LimitedReader{R: f, N: 4 << 20}
		sc := bufio.NewScanner(input)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) > 3 && fields[3] == "07" && strings.HasSuffix(fields[1], suffix) {
				f.Close()
				return result{ok, "", fmt.Sprintf("Есть UDP-сокет на порту %d", port)}
			}
		}
		f.Close()
		incomplete = incomplete || sc.Err() != nil || input.N == 0
	}
	if incomplete {
		return result{unknown, "", "Неполные данные /proc/net/udp*"}
	}
	return result{bad, "", fmt.Sprintf("Нет UDP-сокета на порту %d", port)}
}
