//go:build !windows

package winstart

import (
	"context"
	"errors"
)

var errNotWindows = errors.New("only a Windows PC starts Lunafold this way")

func Install(context.Context, string) (bool, error) { return false, errNotWindows }

func Start(context.Context) error { return errNotWindows }

func HasTask(context.Context) (bool, error) { return false, errNotWindows }

func Remove(context.Context, string) error { return errNotWindows }

func PathAdd(string) (bool, error) { return false, errNotWindows }
