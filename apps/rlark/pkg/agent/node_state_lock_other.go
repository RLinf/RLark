//go:build !linux

package agent

import "fmt"

func lockNodeState(string) (func(), error) {
	return nil, fmt.Errorf("node services currently require Linux")
}

func readNodeState(string) ([]byte, error) {
	return nil, fmt.Errorf("node services currently require Linux")
}
