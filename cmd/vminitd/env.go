package main

import (
	"os"

	pb "github.com/tmc/vz-container/proto"
)

func getenvResponse(key string) *pb.GetenvResponse {
	value, ok := os.LookupEnv(key)
	if !ok {
		return &pb.GetenvResponse{}
	}
	return &pb.GetenvResponse{Value: &value}
}
