package main

import "errors"

func identityPeerPID(uintptr) (int, error) {
	return 0, errors.ErrUnsupported
}

func identityPeerParent(int) (int, error) {
	return 0, errors.ErrUnsupported
}

func identityPeerImagePath(int) (string, error) {
	return "", errors.ErrUnsupported
}
