package appliance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"

	"github.com/appgate/sdp-api-client-go/api/v25/openapi"
	"github.com/appgate/sdpctl/pkg/api"
	appliancepkg "github.com/appgate/sdpctl/pkg/appliance"
	"github.com/appgate/sdpctl/pkg/appliance/change"
	"github.com/appgate/sdpctl/pkg/docs"
	"github.com/appgate/sdpctl/pkg/factory"
	"github.com/appgate/sdpctl/pkg/prompt"
	"github.com/appgate/sdpctl/pkg/util"
	"github.com/hashicorp/go-multierror"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

func NewRenewCertificateCmd(f *factory.Factory) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:     "renew-certificate [appliance-name...]",
		Short:   docs.ApplianceRenewCertificateDoc.Short,
		Long:    docs.ApplianceRenewCertificateDoc.Long,
		Example: docs.ApplianceRenewCertificateDoc.ExampleString(),
		RunE: func(cmd *cobra.Command, args []string) error {
			noInteractive, err := cmd.Flags().GetBool("no-interactive")
			if err != nil {
				return err
			}
			if !f.CanPrompt() {
				noInteractive = true
			}

			a, err := f.Appliance(f.Config)
			if err != nil {
				return err
			}
			// Ctrl+C stops waiting and skips the remaining appliances.
			ctx, stop := signal.NotifyContext(util.BaseAuthContext(a.Token), os.Interrupt)
			defer stop()

			appliances, err := a.List(ctx, nil, []string{"name"}, false)
			if err != nil {
				return err
			}
			stats, _, err := a.ApplianceStatus(ctx, nil, nil, false)
			if err != nil {
				return err
			}
			online, offline, _ := appliancepkg.FilterOnline(appliances, stats.GetData())

			// Fresh map: ParseFilteringFlags writes into the map it is given.
			filter, orderBy, descending := util.ParseFilteringFlags(cmd.Flags(), map[string]map[string]string{"include": {}, "exclude": {}})
			useFilter := all || len(filter["include"]) > 0 || len(filter["exclude"]) > 0

			var selected []openapi.Appliance
			switch {
			case len(args) > 0 && useFilter:
				return errors.New("Appliance names cannot be combined with '--include', '--exclude' or '--all'")
			case len(args) > 0:
				if selected, err = selectByName(appliances, online, args); err != nil {
					return err
				}
			case useFilter:
				if selected, _, err = appliancepkg.FilterAppliances(online, filter, orderBy, descending); err != nil {
					return err
				}
				for _, o := range offline {
					log.WithField("appliance", o.GetName()).Info("Skipping appliance. Appliance is offline")
				}
			case noInteractive:
				return errors.New("No appliances selected. Use arguments, '--include', '--exclude' or '--all' when running without a prompt")
			default:
				if selected, err = renewCertificatePrompt(online); err != nil {
					return err
				}
			}
			if len(selected) == 0 {
				return errors.New("No online appliances matched the selection")
			}
			if host, err := f.Config.GetHost(); err == nil {
				selected = currentControllerLast(selected, host)
			}

			names := make([]string, 0, len(selected))
			for _, s := range selected {
				names = append(names, s.GetName())
			}
			if !noInteractive {
				msg := fmt.Sprintf("The certificate will be renewed on the following appliances, one at a time. Each appliance drops its connections during renewal.\n\n  - %s", strings.Join(names, "\n  - "))
				if err := prompt.AskConfirmation(msg); err != nil {
					return err
				}
			}

			ac := change.ApplianceChange{APIClient: a.APIClient, Token: a.Token}
			var errs *multierror.Error
			// Sequential on purpose: renewal drops the appliance's connections, never run them in parallel.
			for _, s := range selected {
				if ctx.Err() != nil {
					errs = multierror.Append(errs, fmt.Errorf("%s: skipped: %w", s.GetName(), ctx.Err()))
					continue
				}
				fmt.Fprintf(f.IOOutWriter, "Renewing certificate on %s...\n", s.GetName())
				if err := renewCertificate(ctx, a, ac, s.GetId()); err != nil {
					log.WithError(err).WithField("appliance", s.GetName()).Error("certificate renewal failed")
					errs = multierror.Append(errs, fmt.Errorf("%s: %w", s.GetName(), err))
					fmt.Fprintf(f.IOOutWriter, "Failed to renew certificate on %s\n", s.GetName())
					continue
				}
				fmt.Fprintf(f.IOOutWriter, "Renewed certificate on %s\n", s.GetName())
			}
			if errs.ErrorOrNil() != nil {
				return fmt.Errorf("certificate renewal failed on %d of %d appliances: %w", errs.Len(), len(selected), errs)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "renew the certificate on all online appliances in the Collective")
	return cmd
}

// renewCertificate starts the renewal and blocks until the appliance change has completed.
func renewCertificate(ctx context.Context, a *appliancepkg.Appliance, ac change.ApplianceChange, id string) error {
	res, response, err := a.APIClient.AppliancesApi.AppliancesIdRenewCertificatePost(ctx, id).Execute()
	if err != nil {
		return api.HTTPErrorResponse(response, err)
	}
	if res.GetId() == "" {
		return errors.New("no change ID returned for renewal")
	}
	_, err = ac.RetryUntilCompleted(ctx, res.GetId(), id)
	return err
}

// currentControllerLast moves the Controller sdpctl is connected to to the end of the list.
// Its admin API restarts with the new certificate shortly after the renewal change has
// completed, which drops any request sent to it in the meantime.
func currentControllerLast(appliances []openapi.Appliance, host string) []openapi.Appliance {
	current, err := appliancepkg.FindCurrentController(appliances, host)
	if err != nil {
		return appliances
	}
	i := slices.IndexFunc(appliances, func(a openapi.Appliance) bool { return a.GetId() == current.GetId() })
	return append(slices.Delete(appliances, i, i+1), *current)
}

// selectByName returns the appliances whose name exactly matches one of names, in argument order.
// Every name must match an online appliance, so a typo or an offline appliance is never skipped silently.
func selectByName(appliances, online []openapi.Appliance, names []string) ([]openapi.Appliance, error) {
	isOnline := map[string]bool{}
	for _, a := range online {
		isOnline[a.GetId()] = true
	}
	var result []openapi.Appliance
	var errs *multierror.Error
	for _, name := range names {
		i := slices.IndexFunc(appliances, func(a openapi.Appliance) bool { return a.GetName() == name })
		switch {
		case i < 0:
			errs = multierror.Append(errs, fmt.Errorf("no appliance named %q", name))
		case !isOnline[appliances[i].GetId()]:
			errs = multierror.Append(errs, fmt.Errorf("appliance %q is offline", name))
		case !slices.ContainsFunc(result, func(a openapi.Appliance) bool { return a.GetId() == appliances[i].GetId() }):
			result = append(result, appliances[i])
		}
	}
	return result, errs.ErrorOrNil()
}

func renewCertificatePrompt(appliances []openapi.Appliance) ([]openapi.Appliance, error) {
	if len(appliances) == 0 {
		return nil, errors.New("No online appliances to select from")
	}
	choices := make([]string, 0, len(appliances))
	for _, a := range appliances {
		choices = append(choices, fmt.Sprintf("%s ( %s )", a.GetName(), strings.Join(appliancepkg.GetActiveFunctions(a), ", ")))
	}
	indices, err := prompt.PromptMultiSelectIndex("select appliances to renew certificate:", choices, nil)
	if err != nil {
		return nil, err
	}
	result := make([]openapi.Appliance, 0, len(indices))
	for _, i := range indices {
		result = append(result, appliances[i])
	}
	return result, nil
}
