package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jai/feedbackkit/rex-runner/internal/config"
	"github.com/jai/feedbackkit/rex-runner/internal/state"
)

type cordon struct {
	UntilLoad float64 `json:"until_load,omitempty"`
}

type cordons map[string]cordon

// Use the same key for the controller's aliases so an explicit host cannot
// bypass a cordon placed under another name.
func builderHost(cfg config.Config, r *remoteConfig, host string) (string, error) {
	if host == "" || host == "auto" {
		return "", errors.New("--host must name local or a configured builder")
	}
	if host == "local" {
		return host, nil
	}
	if r != nil && (host == r.SSH || host == r.WorkspaceHost) {
		return r.SSH, nil
	}
	name, _ := os.Hostname()
	short, _, _ := strings.Cut(name, ".")
	if strings.EqualFold(host, name) || strings.EqualFold(host, short) || host == workspaceSettings(cfg.StateDir).Host {
		return "local", nil
	}
	return "", fmt.Errorf("unknown builder host %q", host)
}

func cmdCordon(cfg config.Config, command string, args []string) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	host := fs.String("host", "", "local or the configured remote SSH alias")
	var c cordon
	if command == "cordon" {
		fs.Func("until-load", "lift once the 15-minute load average is below this value", func(value string) error {
			n, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
				return errors.New("expected a positive finite number")
			}
			c.UntilLoad = n
			return nil
		})
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *host == "" {
		return errors.New("expected --host <name>")
	}
	p, err := readPlacement(cfg)
	if err != nil {
		return err
	}
	if p.Worker != nil {
		return errors.New("manage builder cordons on the controller")
	}
	key, err := builderHost(cfg, p.Remote, *host)
	if err != nil {
		return err
	}
	_, err = updateCordons(cfg.StateDir, func(cs cordons) bool {
		if command == "cordon" {
			cs[key] = c
		} else {
			delete(cs, key)
		}
		return true
	})
	if err == nil {
		fmt.Printf("%s %s\n", command, key)
	}
	return err
}

// Serialize manual changes with automatic lifts so neither loses a newer rule.
func updateCordons(dir string, change func(cordons) bool) (cordons, error) {
	path := filepath.Join(dir, "cordons.json")
	cs := cordons{}
	err := state.WithChatLock(dir, "builder-cordons", func() error {
		raw, err := os.ReadFile(path)
		if err == nil {
			if err := json.Unmarshal(raw, &cs); err != nil || cs == nil {
				return errors.New("invalid cordons.json")
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if change(cs) {
			return state.WriteAtomic(path, cs)
		}
		return nil
	})
	return cs, err
}

func localLoad15(ctx context.Context) (float64, error) {
	raw, err := probe(ctx, []string{"/usr/sbin/sysctl", "-n", "vm.loadavg"})
	if err != nil {
		return 0, err
	}
	return parseLoad15(raw)
}

func parseLoad15(raw []byte) (float64, error) {
	fields := strings.Fields(strings.Trim(string(raw), "{} \n\t"))
	if len(fields) != 3 {
		return 0, errors.New("invalid vm.loadavg")
	}
	load, err := strconv.ParseFloat(fields[2], 64)
	if err != nil || load < 0 || math.IsInf(load, 0) || math.IsNaN(load) {
		return 0, errors.New("invalid 15-minute load")
	}
	return load, nil
}

func activeCordons(ctx context.Context, cfg config.Config, r *remoteConfig) (cordons, error) {
	return refreshCordons(ctx, cfg.StateDir, r, localLoad15)
}

func refreshCordons(ctx context.Context, dir string, r *remoteConfig, local func(context.Context) (float64, error)) (cordons, error) {
	return updateCordons(dir, func(cs cordons) bool {
		changed := false
		for host, c := range cs {
			if c.UntilLoad <= 0 {
				continue
			}
			var load float64
			var err error
			switch {
			case host == "local":
				load, err = local(ctx)
			case r != nil && host == r.SSH:
				probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				load, err = remoteLoad15(probeCtx, host)
				cancel()
			default:
				continue
			}
			if err != nil {
				log.Printf("keeping %s cordoned: cannot read 15-minute load: %v", host, err)
			} else if load < c.UntilLoad {
				delete(cs, host)
				changed = true
			}
		}
		return changed
	})
}
