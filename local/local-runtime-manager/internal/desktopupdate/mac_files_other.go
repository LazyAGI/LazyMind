//go:build !darwin

package desktopupdate

import (
	"context"
	"errors"
)

func RememberMacFiles(context.Context, ...string) (func(context.Context) error, error) {
	return nil, errors.ErrUnsupported
}
