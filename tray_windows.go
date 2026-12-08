package main

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"fyne.io/systray"
)

//go:embed packaging/icon.ico
var trayIcon []byte

// withTray shows the notification-area icon until the bot stops.
// Left click opens the dashboard, right click shows the menu.
func withTray(ctx context.Context, cancel context.CancelFunc, dir string, done <-chan error) error {
	// Lock or port problems surface immediately; no tray needed for those.
	select {
	case err := <-done:
		return err
	case <-time.After(1500 * time.Millisecond):
	}
	c, _ := loadConfig(dir)
	url := fmt.Sprintf("http://127.0.0.1:%d/", c.Port)
	result := make(chan error, 1)
	go func() {
		result <- <-done
		systray.Quit()
	}()
	onReady := func() {
		systray.SetIcon(trayIcon)
		systray.SetTitle("Solana Paper Desk")
		systray.SetTooltip("Solana Paper Desk V" + version + " · Simulation")
		systray.SetOnTapped(func() { _ = openDashboard(url) })
		open := systray.AddMenuItem("Dashboard öffnen", "Dashboard im Browser öffnen")
		pause := systray.AddMenuItemCheckbox("Neue Einstiege pausieren", "Offene Positionen werden weiter verwaltet", false)
		folder := systray.AddMenuItem("Datenordner öffnen", dir)
		systray.AddSeparator()
		quit := systray.AddMenuItem("Beenden", "Bot beenden")
		go func() {
			for {
				select {
				case <-open.ClickedCh:
					_ = openDashboard(url)
				case <-pause.ClickedCh:
					if a := currentApp.Load(); a != nil {
						if pause.Checked() {
							pause.Uncheck()
							a.send(command{kind: cmdResume})
						} else {
							pause.Check()
							a.send(command{kind: cmdPause})
						}
					}
				case <-folder.ClickedCh:
					_ = openDashboard(dir)
				case <-quit.ClickedCh:
					cancel()
					return
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	systray.Run(onReady, func() {})
	cancel()
	select {
	case err := <-result:
		return err
	case <-time.After(5 * time.Second):
		return nil
	}
}
