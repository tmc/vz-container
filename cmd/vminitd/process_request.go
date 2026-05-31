package main

import (
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const rootProcessNotImplemented = "processes in the root of the vm not implemented"

type processCodedError struct {
	code codes.Code
	msg  string
}

func (e *processCodedError) Error() string {
	return e.msg
}

func processErrorf(code codes.Code, format string, args ...any) error {
	return &processCodedError{
		code: code,
		msg:  fmt.Sprintf(format, args...),
	}
}

func processStatusError(err error) error {
	var coded *processCodedError
	if errors.As(err, &coded) {
		return status.Error(coded.code, err.Error())
	}
	return err
}

func requiredContainerID(id *string) (string, error) {
	if id == nil {
		return "", status.Error(codes.InvalidArgument, rootProcessNotImplemented)
	}
	return *id, nil
}
