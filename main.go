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
	if len(args) > 1 || (len(args) == 1 && args[0] != "test-telegram") {
		return errors.New("usage: remnadog [test-telegram | maintenance on | maintenance off]")
	}
	telegramCfg, err := loadTelegramConfig()
	if err != nil {
		if len(args) == 1 {
			return err
		}
		log.Printf("Telegram disabled: %v", err)
		telegramCfg = telegramConfig{}
	}
	if len(args) == 1 {
		if telegramCfg.token == "" {
			return errors.New("configure Telegram to send a проверка уведомлений")
		}
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		if err := newTelegram(telegramCfg).send(ctx, "["+nodeName()+"] Remnadog | проверка уведомлений"); err != nil {
			return err
		}
		log.Print("Telegram проверка уведомлений delivered")
		return nil
	}
	cfg, err := loadWatchConfig()
	if err != nil {
		return err
	}
	notify := func(string) {}
	if telegramCfg.token != "" {
		sender := newTelegram(telegramCfg)
		go sender.run(ctx)
		notify = sender.enqueue
	}
	newWatchdog(cfg, newDockerEngine(cfg.socket), notify).run(ctx)
	return nil
}
