package main

import "log/slog"

const version = "0.1.0-dev"

func main() {
	slog.Info("campus-room-status initialized", "version", version)
}
