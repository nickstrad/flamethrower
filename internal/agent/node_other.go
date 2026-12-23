//go:build !linux

package agent

import "errors"

func lockStateDir(dir string) (func(), error) {
	return nil, errors.New("the agent runs on Linux only")
}

func diskFree(dir string) (int64, error) { return 0, errors.New("linux only") }
