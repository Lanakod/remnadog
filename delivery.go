package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const maxPending = 80
const maxRetry = 24 * time.Hour
const previousAlert = "\nПредыдущее оповещение не подтверждено:\n"

type notice struct {
	Key, Message, Scope string
	Ready               time.Time
}
type pendingFile struct {
	Destination string
	Items       []notice
	RetryAfter  time.Time
}

// A single worker owns network I/O. Enqueue only waits for atomic local
// persistence. A crash between remote acceptance and local ack can duplicate
// one delivery. Never acknowledge a newer transition for the same object.
type outbox struct {
	restored bool
	mu       sync.Mutex
	flushAt  time.Time
	data     pendingFile
	dir      string
	wake     chan struct{}
	sender   *telegram
	group    map[string]bool
	scopes   map[string]string
}

func destination(node string, c telegramConfig) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", node, c.chat, c.thread))))
}

func newOutbox(dir, node string, t *telegram) *outbox {
	q := &outbox{dir: dir, sender: t, wake: make(chan struct{}, 1), group: map[string]bool{"DNS": true, "DNS traffic": true, "Docker:" + env("AGH_CONTAINER", "adguardhome"): true, "Docker:" + env("DNSDIST_CONTAINER", "dnsdist"): true}}
	q.data.Destination = destination(node, t.telegramConfig)
	f, err := os.Open(q.path())
	if os.IsNotExist(err) {
		return q
	}
	if err != nil {
		log.Print("Нет доступа к очереди Telegram")
		return q
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 2<<20))
	var saved pendingFile
	if err != nil || len(b) >= 2<<20 || json.Unmarshal(b, &saved) != nil || len(saved.Items) > maxPending {
		log.Print("Очередь Telegram повреждена")
		return q
	}
	if saved.Destination != q.data.Destination {
		log.Print("Изменился получатель или узел Telegram, старая очередь не отправляется")
		return q
	}
	now := time.Now()
	if saved.RetryAfter.After(now.Add(maxRetry)) {
		log.Print("Недопустимый срок повтора Telegram, повтор через минуту")
		saved.RetryAfter = now.Add(time.Minute)
	}
	seen := map[string]bool{}
	for i, v := range saved.Items {
		if v.Ready.After(now.Add(time.Minute)) {
			log.Print("Недопустимый срок события Telegram, повтор через секунду")
			saved.Items[i].Ready = now.Add(time.Second)
		}
		if seen[v.Key] || v.Key == "" || len(v.Key) > 512 || v.Message == "" || utf8.RuneCountInString(v.Message) > 3900 {
			log.Print("Ошибка данных очереди Telegram")
			return q
		}
		seen[v.Key] = true
	}
	q.restored = true
	q.data = saved
	return q
}

// If the outbox was lost, Last is no longer evidence that an active
// incident will reach this destination. Reconfirm only affected objects.
func (q *outbox) attach(w *watchdog) {
	w.destination = q.data.Destination
	q.restrict(w.notificationScopes())
	if !q.restored {
		count := 0
		for key, r := range w.records {
			if r != nil && r.Scope != "" && r.Scope == q.scopes[key] && r.Level != ok && r.Level != start && !r.Last.IsZero() {
				delete(w.records, key)
				count++
			}
		}
		if count > 0 {
			log.Printf("Очередь Telegram не восстановлена, заново проверяем активные инциденты: %d", count)
		}
	}
	w.deliver = q.enqueue
	w.canSave = q.durable
}

// Called once, before the worker starts. A changed target must not inherit
// notifications from its previous configuration.
func (q *outbox) restrict(scopes map[string]string) {
	q.scopes = scopes
	kept := q.data.Items[:0]
	for _, v := range q.data.Items {
		if scope, ok := scopes[v.Key]; ok && scope == v.Scope {
			kept = append(kept, v)
		}
	}
	if len(kept) != len(q.data.Items) {
		q.data.Items = kept
		q.save()
	}
}

func (q *outbox) path() string { return filepath.Join(q.dir, "telegram.json") }

func (q *outbox) durable() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.flushAt.IsZero()
}

func (q *outbox) save() {
	if writeState(q.dir, q.path(), q.data) != nil {
		log.Print("Не удалось сохранить очередь Telegram, повтор через 10 секунд")
		q.flushAt = time.Now().Add(10 * time.Second)
		return
	}
	q.flushAt = time.Time{}
}

func (q *outbox) enqueue(key, msg string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(key) > 512 || key == "" || msg == "" {
		return false
	}
	ready := time.Now()
	if q.group[key] {
		ready = ready.Add(time.Second)
	}
	idx := len(q.data.Items)
	for i, old := range q.data.Items {
		if old.Key == key {
			idx = i
			if ready.After(old.Ready) {
				ready = old.Ready
			}
			// Keep at most one earlier unacknowledged incident. A partial
			// recovery must not erase a preceding complete outage.
			if !strings.Contains(msg, ": DOWN\n") {
				earlier, history, _ := strings.Cut(old.Message, previousAlert)
				if strings.Contains(history, ": DOWN\n") {
					earlier = history
				}
				if strings.Contains(earlier, ": DOWN\n") || (strings.Contains(msg, ": RECOVERED\n") && !strings.Contains(earlier, ": RECOVERED\n")) {
					msg += previousAlert + earlier
				}
			}
			break
		}
	}
	if idx == maxPending {
		log.Print("Очередь Telegram заполнена")
		return false
	}
	if utf8.RuneCountInString(msg) > 3900 {
		msg = string([]rune(msg)[:3899]) + "…"
	}
	v := notice{key, msg, q.scopes[key], ready}
	if idx == len(q.data.Items) {
		q.data.Items = append(q.data.Items, v)
	} else {
		q.data.Items[idx] = v
	}
	q.save()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

// Select a batch only after rate limiting. This avoids replaying a superseded
// outage after a long Telegram retry_after.
func (q *outbox) batch(now time.Time) ([]notice, time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.flushAt.IsZero() && !now.Before(q.flushAt) {
		q.save()
	}
	next := q.flushAt
	if len(q.data.Items) == 0 {
		return nil, next
	}
	if now.Before(q.data.RetryAfter) {
		if !next.IsZero() && next.Before(q.data.RetryAfter) {
			return nil, next
		}
		return nil, q.data.RetryAfter
	}

	for _, v := range q.data.Items {
		if now.Before(v.Ready) {
			if next.IsZero() || v.Ready.Before(next) {
				next = v.Ready
			}
			continue
		}
		batch := []notice{v}
		if q.group[v.Key] {
			size := utf8.RuneCountInString(v.Message)
			for _, other := range q.data.Items {
				if other.Key == v.Key || !q.group[other.Key] {
					continue
				}
				n := utf8.RuneCountInString(other.Message) + 2
				if size+n <= 3900 {
					size += n
					batch = append(batch, other)
				}
			}
		}
		return batch, time.Time{}
	}
	return nil, next
}

func (q *outbox) complete(batch []notice, delivered bool, retry time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.data.RetryAfter = retry
	for _, sent := range batch {
		for i, v := range q.data.Items {
			if sent == v {
				q.data.Items = append(q.data.Items[:i], q.data.Items[i+1:]...)
				if !delivered {
					q.data.Items = append(q.data.Items, v)
				}
				break
			}
		}
	}
	q.save()
}

func (q *outbox) run(ctx context.Context) {
	delay := time.Second
	for ctx.Err() == nil {
		batch, next := q.batch(time.Now())
		if len(batch) == 0 {
			var timer <-chan time.Time
			if !next.IsZero() {
				timer = time.After(time.Until(next))
			}
			select {
			case <-ctx.Done():
				return
			case <-q.wake:
			case <-timer:
			}
			continue
		}
		parts := make([]string, len(batch))
		for i, v := range batch {
			parts[i] = v.Message
		}
		body, err := q.sender.payload(strings.Join(parts, "\n\n"))
		var code int
		var after time.Duration
		if err == nil {
			code, after = q.sender.sendOnce(ctx, body)
		}
		if code == http.StatusOK {
			delay = time.Second
			q.complete(batch, true, time.Now().Add(delay))
			continue
		}
		if ctx.Err() != nil {
			return
		}
		log.Printf("Telegram: доставка не подтверждена (код %d), будет повтор", code)
		q.complete(batch, false, time.Now().Add(min(maxRetry, max(delay, after))))
		delay = min(5*time.Minute, delay*2)
	}
}
