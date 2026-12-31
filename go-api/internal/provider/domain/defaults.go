package domain

import (
	"context"
	"errors"
)

var ErrDefaultLease = errors.New("lost workspace plugin initialization lease")

type PluginDefaults struct {
	Tenant, Lease, Task    string
	PluginIDs, Identifiers []string
	Attempt                int32
}

type InitialModel struct {
	Type, Provider, Model string
	Automatic             bool
}

type DefaultPluginStore interface {
	HasDefaultLLM(context.Context, string) (bool, error)
	ClaimPluginDefaults(context.Context) (*PluginDefaults, error)
	PinDefaultPackages(context.Context, PluginDefaults, []string) error
	AwaitDefaultInstall(context.Context, PluginDefaults, string) error
	RetryPluginDefaults(context.Context, PluginDefaults) error
	FinishPluginDefaults(context.Context, PluginDefaults, []InitialModel, string) error
}
