// Command mrsmith-agent runs on a node and reports to the MRSmith panel.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"mrsmith/internal/agent"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/version"
)

const usage = `mrsmith-agent — агент MRSmith для нод.

  mrsmith-agent enroll --panel https://панель --code КОД [--mode manage|observe]
  mrsmith-agent run       работать (так запускает systemd)
  mrsmith-agent status    к какой панели подключён
  mrsmith-agent version
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "enroll":
		err = enroll(os.Args[2:])
	case "run":
		err = run(os.Args[2:])
	case "status":
		err = status(os.Args[2:])
	case "known": // for the installer
		err = known(os.Args[2:])
	case "authorize-key": // the agent calls it itself, see agent/sshkey.go
		var out string
		if out, err = agent.AuthorizeKeyCommand(os.Args[2:]); out != "" {
			fmt.Println(out)
		}
	case "version", "--version", "-v":
		fmt.Println(version.Version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Ошибка:", err)
		os.Exit(1)
	}
}

func enroll(args []string) error {
	fs := flag.NewFlagSet("enroll", flag.ExitOnError)
	panel := fs.String("panel", "", "адрес панели")
	code := fs.String("code", "", "одноразовый код из панели")
	mode := fs.String("mode", nodeproto.ModeManage, "manage — панель может настраивать сервер, observe — только наблюдение")
	conf := fs.String("config", agent.DefaultConfig, "файл настроек")
	_ = fs.Parse(args)
	base, err := agent.CheckPanel(*panel)
	if err != nil {
		return err
	}
	if *mode != nodeproto.ModeManage && *mode != nodeproto.ModeObserve {
		return fmt.Errorf("режим: manage или observe")
	}
	col := &agent.Collector{Mode: *mode}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	info := col.Info()
	info.Addrs = agent.PublicAddrs() // by them the panel knows a server again
	res, err := agent.NewClient(base, "").Enroll(ctx, *code, info)
	if err != nil {
		return err
	}
	cfg := &agent.Config{Panel: base, NodeID: res.NodeID, Token: res.Token, Mode: *mode}
	if err := cfg.Save(*conf); err != nil {
		return err
	}
	if res.Name != "" {
		fmt.Printf("Сервер занял место ноды «%s» на %s\n", res.Name, base)
	} else {
		fmt.Println("Нода подключена к", base)
	}
	return nil
}

// known fails only when the panel says that it does not know this agent: the
// node was deleted there. No answer is not a no.
func known(args []string) error {
	fs := flag.NewFlagSet("known", flag.ExitOnError)
	conf := fs.String("config", agent.DefaultConfig, "файл настроек")
	_ = fs.Parse(args)
	cfg, err := agent.LoadConfig(*conf)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := agent.NewClient(cfg.Panel, cfg.Token).Cert(ctx, ""); agent.Refused(err) {
		return err
	}
	return nil
}

func run(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	conf := fs.String("config", agent.DefaultConfig, "файл настроек")
	_ = fs.Parse(args)
	cfg, err := agent.LoadConfig(*conf)
	if err != nil {
		return err
	}
	// journald adds its own time stamps.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	agent.GoEasy()
	return agent.New(cfg, log).Run(ctx)
}

func status(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	conf := fs.String("config", agent.DefaultConfig, "файл настроек")
	_ = fs.Parse(args)
	cfg, err := agent.LoadConfig(*conf)
	if err != nil {
		return err
	}
	fmt.Printf("Панель: %s\nНода:   %s\nРежим:  %s\nВерсия: %s\n", cfg.Panel, cfg.NodeID, cfg.Mode, version.Version)
	return nil
}
