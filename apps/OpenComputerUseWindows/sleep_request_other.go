//go:build !windows

package main

import "errors"

func acquireSleepRequest(sleepOptions) (func(), error) {
	return nil, errors.New("Windows execution state requires Windows")
}
