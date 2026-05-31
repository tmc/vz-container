package main

import "errors"

var errRootProcessNotImplemented = errors.New("processes in the root of the vm not implemented")

func requiredContainerID(id *string) (string, error) {
	if id == nil {
		return "", errRootProcessNotImplemented
	}
	return *id, nil
}
