package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "preview-notifications" && (len(args) == 1 || len(args) == 2 && args[1] == "--html") {
		return previewNotifications(os.Stdout, len(args) == 2)
	}
	if len(args) == 2 && args[0] == "maintenance" {
		path := filepath.Join(env("STATE_DIR", "/state"), "maintenance")
		switch args[1] {
		case "on":
			file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
			if err != nil {
				return errors.New("cannot create maintenance flag")
			}
			return file.Close()
		case "off":
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return errors.New("cannot remove maintenance flag")
			}
			return nil
		}
	}
	if len(args) > 1 || (len(args) == 1 && args[0] != "test-telegram" && args[0] != "check-config") {
		return errors.New("usage: remnadog [preview-notifications [--html] | check-config | test-telegram | maintenance on | maintenance off]")
	}
	telegramCfg, err := loadTelegramConfig()
	if err != nil {
		if len(args) == 1 {
			return err
		}
		log.Printf("Telegram disabled: %v", err)
		telegramCfg = telegramConfig{}
	}
	if len(args) == 1 && args[0] == "test-telegram" {
		if telegramCfg.token == "" {
			return errors.New("Для проверки уведомлений настройте Telegram")
		}
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		if err := newTelegram(telegramCfg).sendRendered(ctx, renderTest(nodeName(), time.Now(), env("TELEGRAM_BOT_TOKEN_FILE", "") != "", telegramCfg.proxy != nil)); err != nil {
			return err
		}
		log.Print("Проверочное сообщение доставлено в Telegram")
		return nil
	}
	cfg, err := loadWatchConfig()
	if err != nil {
		if len(args) == 0 && env("WAIT_ON_CONFIG_ERROR", "false") == "true" {
			log.Printf("Ошибка конфигурации: %v. Исправьте настройки и пересоздайте контейнер.", err)
			<-ctx.Done()
			return nil
		}
		return err
	}
	if len(args) == 1 {
		if len(cfg.services) > 0 {
			info, e := os.Stat(cfg.socket)
			if e != nil || info.Mode()&os.ModeSocket == 0 {
				return errors.New("DOCKER_SOCKET недоступен или не является Unix-сокетом. Проверьте compose.docker.yaml и DOCKER_SOCKET_GID")
			}
		}
		f, err := os.CreateTemp(cfg.stateDir, ".check-*")
		if err != nil {
			return errors.New("STATE_DIR недоступен для записи")
		}
		if err = f.Close(); err != nil {
			return errors.New("Ошибка записи в STATE_DIR")
		}
		if os.Remove(f.Name()) != nil {
			return errors.New("Ошибка удаления временного файла в STATE_DIR")
		}
		return nil
	}
	w := newWatchdog(cfg, newDockerEngine(cfg.socket), func(string) {})
	if telegramCfg.token != "" {
		q := newOutbox(cfg.stateDir, cfg.node, newTelegram(telegramCfg))
		q.attach(w)
		go q.run(ctx)
	}
	w.run(ctx)
	return nil
}
