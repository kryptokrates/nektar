package main

import (
	"os"
	"strings"
	"sync/atomic"

	"github.com/kryptokrates/nektar-core/sysutil"
)

const HomeLeaseFile = sysutil.HomeLeaseFile

var ErrHomeLeased = sysutil.ErrHomeLeased

var (
	takeHomeLeaseFlag   atomic.Bool
	identifyCurrentHost = sysutil.DefaultIdentifyHomeLeaseHost
)

// SetTakeHomeLease enables one-shot host lease takeover for the current CLI invocation (`--take-lease`).
func SetTakeHomeLease(take bool) {
	takeHomeLeaseFlag.Store(take)
}

func currentHomeLeaseOptions() sysutil.HomeLeaseOptions {
	take := takeHomeLeaseFlag.Load() || strings.TrimSpace(os.Getenv("NEKTAR_TAKE_LEASE")) == "1"
	return sysutil.HomeLeaseOptions{
		TakeLease: take,
		HostID:    strings.TrimSpace(os.Getenv("NEKTAR_HOST_ID")),
		Override:  "--take-lease (or NEKTAR_TAKE_LEASE=1)",
		Identify:  identifyCurrentHost,
	}
}

func VerifyAndRefreshHomeLease(home string, opt sysutil.HomeLeaseOptions) error {
	return sysutil.VerifyAndRefreshHomeLease(home, opt)
}

func ReadHomeLease(home string) (*sysutil.HomeLease, error) {
	return sysutil.ReadHomeLease(home)
}
