// Command discorddpi opens Discord on Windows through a local ByeDPI engine.
package main

import (
	"bytes"
	"context"
	"embed"
	"os"
	"path/filepath"

	"discorddpi/probe/internal/launcher"
	"discorddpi/probe/internal/route"
	"discorddpi/probe/internal/scan"
	"discorddpi/probe/internal/strategy"
)

// assets holds ciadpi.exe and strategies.json, put there by scripts/build-windows-app.sh.
//
//go:embed assets
var assets embed.FS

func main() {
	if len(os.Args) == 3 && os.Args[1] == redirectFlag {
		if runHelper(os.Args[2]) != nil {
			os.Exit(1) // the app that asked for the helper shows the problem
		}
		return
	}
	if !claimSingleInstance() {
		return
	}
	if err := run(); err != nil {
		showError("DiscordDPI başlatılamadı. Antivirüs programın bir dosyayı engellemiş olabilir.\n\n" + err.Error())
		os.Exit(1)
	}
}

func run() error {
	local, err := os.UserCacheDir() // %LOCALAPPDATA%
	if err != nil {
		return err
	}
	folder := filepath.Join(local, "DiscordDPI")
	binary, err := unpackEngine(folder)
	if err != nil {
		return err
	}
	list, err := assets.ReadFile("assets/strategies.json")
	if err != nil {
		return err
	}
	strategies, err := strategy.Load(bytes.NewReader(list), "windows")
	if err != nil {
		return err
	}
	window, err := newWindow()
	if err != nil {
		return err
	}
	scanner := scan.New()
	connection := &connection{binary: binary, report: filepath.Join(folder, reportFile)}
	connection.route = &route.Route{Resolve: scan.LookupDoH, Fallback: systemLookup, Dial: connection.dial}
	updater := &redirect{route: connection.route}
	app := launcher.New(launcher.Deps{
		Strategies: strategies,
		Scan: func(ctx context.Context, list []strategy.Strategy) (scan.Report, error) {
			return scanner.Scan(ctx, binary, list)
		},
		StartEngine: connection.start,
		Discord:     discord{root: filepath.Join(local, "Discord")},
		Redirect:    updater.start,
		Store:       launcher.Store{Path: filepath.Join(folder, "settings.json")},
		Notify: func(view launcher.View) {
			connection.status.Store(int32(view.Status))
			window.show(view)
		},
	})
	window.do = app.Do
	go connection.keepReport()
	go func() {
		app.Run(context.Background())
		window.close()
	}()
	window.loop()
	return nil
}

// unpackEngine writes the embedded ciadpi.exe unless the same file is there already.
func unpackEngine(folder string) (string, error) {
	data, err := assets.ReadFile("assets/ciadpi.exe")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(folder, "ciadpi.exe")
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return path, nil
	}
	return path, os.WriteFile(path, data, 0o700)
}
