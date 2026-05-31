package main

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const rootProcessNotImplemented = "processes in the root of the vm not implemented"

func requiredContainerID(id *string) (string, error) {
	if id == nil {
		return "", status.Error(codes.InvalidArgument, rootProcessNotImplemented)
	}
	return *id, nil
}
