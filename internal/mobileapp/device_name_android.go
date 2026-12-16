//go:build android

package mobileapp

import (
	"context"
	"github.com/egoist/mygo"
)

func platformDeviceName() string {
	var reply struct {
		Name string `json:"name"`
	}
	if mygo.Native("remoteinput").Call(context.Background(), "deviceName", nil, &reply) == nil {
		return reply.Name
	}
	return ""
}
