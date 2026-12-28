package appliance

import (
	"context"
	"fmt"
	"time"

	"github.com/appgate/sdp-api-client-go/api/v25/openapi"
	"github.com/appgate/sdpctl/pkg/filter"
	"github.com/appgate/sdpctl/pkg/tui"
	"github.com/appgate/sdpctl/pkg/util"
	"github.com/cenkalti/backoff/v4"
	log "github.com/sirupsen/logrus"
)

type WaitForApplianceStatus interface {
	WaitForApplianceState(ctx context.Context, appliance openapi.Appliance, want []string, tracker *tui.Tracker) error
	// WaitForStatus tries appliance stats until the appliance has want status or it reaches the timeout
	WaitForApplianceStatus(ctx context.Context, appliance openapi.Appliance, want []string, tracker *tui.Tracker) error
}

type ApplianceStatus struct {
	Appliance *Appliance
}

func (u *ApplianceStatus) WaitForApplianceStatus(ctx context.Context, appliance openapi.Appliance, want []string, tracker *tui.Tracker) error {
	logEntry := log.WithFields(log.Fields{
		"appliance": appliance.GetName(),
	})
	logEntry.WithField("want", want).Info("Polling for the appliance status")
	return backoff.Retry(func() error {
		stats, _, err := u.Appliance.ApplianceStatus(ctx, filter.Filter{}, nil, false)
		if err != nil {
			return err
		}
		for _, stat := range stats.GetData() {
			if stat.GetId() == appliance.GetId() {
				current := stat.GetStatus()
				logEntry.WithFields(log.Fields{
					"current": current,
				}).Debug("Received appliance status")
				if tracker != nil {
					tracker.Update(current)
				}
				if !util.InSlice(current, want) {
					return fmt.Errorf("Want status %s, got %s", want, current)
				}
				logEntry.WithField("status", current).Info("Reached the wanted appliance status")
			}
		}
		return nil

	}, backoff.WithContext(backoff.NewExponentialBackOff(), ctx))
}

func (u *ApplianceStatus) WaitForApplianceState(ctx context.Context, appliance openapi.Appliance, want []string, tracker *tui.Tracker) error {
	b := backoff.WithContext(&backoff.ExponentialBackOff{
		InitialInterval:     10 * time.Second,
		RandomizationFactor: 0.7,
		Multiplier:          2,
		MaxInterval:         20 * time.Second,
		MaxElapsedTime:      10 * time.Minute,
		Stop:                backoff.Stop,
		Clock:               backoff.SystemClock,
	}, ctx)
	logEntry := log.WithFields(log.Fields{
		"appliance": appliance.GetName(),
	})

	logEntry.WithField("want", want).Info("Polling for the appliance state")
	timeoutMult := 1
	return backoff.Retry(func() error {
		ctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMult)*5*time.Second)
		defer cancel()
		stats, _, err := u.Appliance.ApplianceStatus(ctx, filter.Filter{}, nil, false)
		if err != nil {
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= 0 {
				logEntry.WithError(err).Warn("Timeout reached while waiting for appliance state. Increasing timeout")
				timeoutMult *= 2
			}
			return err
		}

		for _, stat := range stats.GetData() {
			if stat.GetId() == appliance.GetId() {
				state := stat.GetState()
				fields := log.Fields{
					"current": state,
				}
				logEntry.WithFields(fields).Debug("Received appliance state")
				if tracker != nil {
					tracker.Update(state)
				}
				if !util.InSlice(state, want) {
					return fmt.Errorf("Never reached desired state %s", want)
				}
			}
		}
		logEntry.Info("Reached wanted appliance state")
		return nil
	}, b)
}
