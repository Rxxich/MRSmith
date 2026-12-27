//go:build !linux

package agent

import "errors"

func tellSets([]setOrder) error { return errors.ErrUnsupported }
