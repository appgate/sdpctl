package appliance

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/appgate/sdp-api-client-go/api/v25/openapi"
	"github.com/appgate/sdpctl/pkg/filter"
	"github.com/appgate/sdpctl/pkg/network"
	"github.com/appgate/sdpctl/pkg/tui"
	"github.com/appgate/sdpctl/pkg/util"
	"github.com/cenkalti/backoff/v4"
	"github.com/hashicorp/go-multierror"
	"github.com/hashicorp/go-version"
	log "github.com/sirupsen/logrus"
	"github.com/vbauerster/mpb/v8"
	"golang.org/x/sync/errgroup"
)

const (
	FunctionController          = "Controller"
	FunctionGateway             = "Gateway"
	FunctionPortal              = "Portal"
	FunctionConnector           = "Connector"
	FunctionLogServer           = "LogServer"
	FunctionLogForwarder        = "LogForwarder"
	FunctionMetricsAggregator   = "Metrics Aggregator"
	FunctionTelemetryAggregator = "Telemetry Aggregator"
	FunctionConnectionBroker    = "Connection Broker"
	FilterDelimiter             = filter.Delimiter
)

// GroupByFunctions group appliances by function
func GroupByFunctions(appliances []openapi.Appliance) map[string][]openapi.Appliance {
	r := make(map[string][]openapi.Appliance)
	for _, a := range appliances {
		if v, ok := a.GetControllerOk(); ok && v.GetEnabled() {
			r[FunctionController] = append(r[FunctionController], a)
		}
		if v, ok := a.GetGatewayOk(); ok && v.GetEnabled() {
			r[FunctionGateway] = append(r[FunctionGateway], a)
		}
		if v, ok := a.GetPortalOk(); ok && v.GetEnabled() {
			r[FunctionPortal] = append(r[FunctionPortal], a)
		}
		if v, ok := a.GetConnectorOk(); ok && v.GetEnabled() {
			r[FunctionConnector] = append(r[FunctionConnector], a)
		}
		if v, ok := a.GetLogServerOk(); ok && v.GetEnabled() {
			r[FunctionLogServer] = append(r[FunctionLogServer], a)
		}
		if v, ok := a.GetLogForwarderOk(); ok && v.GetEnabled() {
			r[FunctionLogForwarder] = append(r[FunctionLogForwarder], a)
		}
		if v, ok := a.GetMetricsAggregatorOk(); ok && v.GetEnabled() {
			r[FunctionMetricsAggregator] = append(r[FunctionMetricsAggregator], a)
		}
		if v, ok := a.GetTelemetryAggregatorOk(); ok && v.GetEnabled() {
			r[FunctionTelemetryAggregator] = append(r[FunctionTelemetryAggregator], a)
		}
		if v, ok := a.GetConnectionBrokerOk(); ok && v.GetEnabled() {
			r[FunctionConnectionBroker] = append(r[FunctionConnectionBroker], a)
		}
	}
	return r
}

// ActiveFunctions returns a map of all active functions in the appliances.
func ActiveFunctions(appliances []openapi.Appliance) map[string]bool {
	functions := make(map[string]bool)
	for _, a := range appliances {
		res := GetActiveFunctions(a)
		if util.InSlice(FunctionController, res) {
			functions[FunctionController] = true
		}
		if util.InSlice(FunctionGateway, res) {
			functions[FunctionGateway] = true
		}
		if util.InSlice(FunctionPortal, res) {
			functions[FunctionPortal] = true
		}
		if util.InSlice(FunctionConnector, res) {
			functions[FunctionConnector] = true
		}
		if util.InSlice(FunctionLogServer, res) {
			functions[FunctionLogServer] = true
		}
		if util.InSlice(FunctionLogForwarder, res) {
			functions[FunctionLogForwarder] = true
		}
		if util.InSlice(FunctionMetricsAggregator, res) {
			functions[FunctionMetricsAggregator] = true
		}
		if util.InSlice(FunctionTelemetryAggregator, res) {
			functions[FunctionTelemetryAggregator] = true
		}
		if util.InSlice(FunctionConnectionBroker, res) {
			functions[FunctionConnectionBroker] = true
		}
	}
	return functions
}

func GetActiveFunctions(appliance openapi.Appliance) []string {
	functions := []string{}

	if v, ok := appliance.GetControllerOk(); ok && v.GetEnabled() {
		functions = append(functions, FunctionController)
	}
	if v, ok := appliance.GetGatewayOk(); ok && v.GetEnabled() {
		functions = append(functions, FunctionGateway)
	}
	if v, ok := appliance.GetPortalOk(); ok && v.GetEnabled() {
		functions = append(functions, FunctionPortal)
	}
	if v, ok := appliance.GetConnectorOk(); ok && v.GetEnabled() {
		functions = append(functions, FunctionConnector)
	}
	if v, ok := appliance.GetLogServerOk(); ok && v.GetEnabled() {
		functions = append(functions, FunctionLogServer)
	}
	if v, ok := appliance.GetLogForwarderOk(); ok && v.GetEnabled() {
		functions = append(functions, FunctionLogForwarder)
	}
	if v, ok := appliance.GetMetricsAggregatorOk(); ok && v.GetEnabled() {
		functions = append(functions, FunctionMetricsAggregator)
	}
	if v, ok := appliance.GetTelemetryAggregatorOk(); ok && v.GetEnabled() {
		functions = append(functions, FunctionTelemetryAggregator)
	}
	if v, ok := appliance.GetConnectionBrokerOk(); ok && v.GetEnabled() {
		functions = append(functions, FunctionConnectionBroker)
	}

	return functions
}

// FilterAvailable return lists of online, offline, errors that will be used during upgrade
func FilterAvailable(appliances []openapi.Appliance, stats []openapi.ApplianceWithStatus) ([]openapi.Appliance, []openapi.Appliance, error) {
	result := make([]openapi.Appliance, 0)
	offline := make([]openapi.Appliance, 0)
	var err error
	// filter out offline appliances
	for _, a := range appliances {
		for _, stat := range stats {
			if a.GetId() == stat.GetId() {
				if StatsIsOnline(stat) {
					result = append(result, a)
				} else {
					offline = append(offline, a)
				}
			}
		}
	}
	for _, a := range offline {
		if v, ok := a.GetControllerOk(); ok && v.GetEnabled() {
			err = multierror.Append(err, fmt.Errorf("Cannot start the operation since a Controller %q is offline", a.GetName()))
		}
		if v, ok := a.GetLogServerOk(); ok && v.GetEnabled() {
			err = multierror.Append(err, fmt.Errorf("Cannot start the operation since a LogServer %q is offline", a.GetName()))
		}
	}
	return result, offline, err
}

func FilterOnline(appliances []openapi.Appliance, stats []openapi.ApplianceWithStatus) ([]openapi.Appliance, []openapi.Appliance, error) {
	result := make([]openapi.Appliance, 0)
	offline := make([]openapi.Appliance, 0)
	var err error
	// filter out offline appliances
	for _, a := range appliances {
		for _, stat := range stats {
			if a.GetId() == stat.GetId() {
				if StatsIsOnline(stat) {
					result = append(result, a)
				} else {
					offline = append(offline, a)
				}
			}
		}
	}
	return result, offline, err
}

func FilterActivated(appliances []openapi.Appliance) (active []openapi.Appliance, inactive []openapi.Appliance) {
	inactive = []openapi.Appliance{}
	active = []openapi.Appliance{}
	for _, a := range appliances {
		if a.GetActivated() {
			active = append(active, a)
			continue
		}
		inactive = append(inactive, a)
	}
	return
}

func GetApplianceVersion(appliance openapi.Appliance, stats openapi.ApplianceWithStatusList) (*version.Version, error) {
	for _, s := range stats.GetData() {
		if s.GetId() == appliance.GetId() {
			if !StatsIsOnline(s) {
				return nil, fmt.Errorf("can't get current version of %s, the appliance is offline", appliance.GetName())
			}
			return ParseVersionString(s.GetApplianceVersion())
		}
	}
	return nil, fmt.Errorf("Could not determine appliance version %s", appliance.GetName())
}

// FindPrimaryController The given hostname should match one of the Controller's actual admin hostname.
// Hostnames should be compared in a case insensitive way.
func FindPrimaryController(appliances []openapi.Appliance, hostname string, validate bool) (*openapi.Appliance, error) {
	controllers := make([]openapi.Appliance, 0)
	type details struct {
		ID        string
		Hostnames []string
		Appliance openapi.Appliance
	}
	data := make(map[string]details)
	for _, a := range appliances {
		if v, ok := a.GetControllerOk(); ok && v.GetEnabled() {
			controllers = append(controllers, a)
		}
	}
	for _, controller := range controllers {
		var hostnames []string
		if v, ok := controller.GetAdminInterfaceOk(); ok {
			hostnames = append(hostnames, strings.ToLower(v.GetHostname()))
		}
		data[controller.GetId()] = details{
			ID:        controller.GetId(),
			Hostnames: hostnames,
			Appliance: controller,
		}
	}
	count := 0
	var candidate *openapi.Appliance
	for _, c := range data {
		if util.InSlice(strings.ToLower(hostname), c.Hostnames) {
			count++
			candidate = &c.Appliance
			break
		}
	}
	if count > 1 {
		return nil, fmt.Errorf(
			"The given Controller hostname %s is used by more than one appliance"+
				"A unique Controller admin (or peer) hostname is required to perform the upgrade",
			hostname,
		)
	}
	if candidate != nil {
		if validate {
			if err := ValidateHostname(*candidate, hostname); err != nil {
				return nil, err
			}
		}
		log.WithField("appliance", candidate.GetName()).Info("primary controller")
		return candidate, nil
	}
	return nil, fmt.Errorf(
		"Unable to match the given Controller hostname %q with the actual Controller admin (or peer) hostname",
		hostname,
	)
}

func ValidateHostname(controller openapi.Appliance, hostname string) error {
	var h string
	if ai, ok := controller.GetAdminInterfaceOk(); ok {
		h = ai.GetHostname()
	}
	if len(h) <= 0 {
		return fmt.Errorf("Failed to determine hostname for the Controller admin interface")
	}

	cHost := strings.ToLower(h)
	nHost := strings.ToLower(hostname)
	if cHost != nHost {
		log.WithFields(log.Fields{
			"controller-hostname": cHost,
			"connected-hostname":  nHost,
		}).Error("no match")
		return fmt.Errorf("Hostname validation failed. Pass the --actual-hostname flag to use the real Controller hostname")
	}

	if ips, err := network.ResolveHostnameIPs(nHost); err == nil && len(ips) > 1 {
		return errors.New("Failed to validate hostname uniqueness: the given hostname resolves to more than one IP address: " + strings.Join(ips, ", "))
	}

	return nil
}

func FindCurrentController(appliances []openapi.Appliance, hostname string) (*openapi.Appliance, error) {
	l := strings.ToLower(hostname)
	for _, a := range appliances {
		hostnames := []string{}
		hostnames = append(hostnames, strings.ToLower(a.GetHostname()))
		if v, ok := a.GetAdminInterfaceOk(); ok {
			hostnames = append(hostnames, strings.ToLower(v.GetHostname()))
		}
		if util.InSlice(l, hostnames) {
			return &a, nil
		}
	}
	return nil, errors.New("No host Controller found")
}

// AutoscalingGateways return the template appliance and all gateways
func AutoscalingGateways(appliances []openapi.Appliance) (*openapi.Appliance, []openapi.Appliance) {
	autoscalePrefix := "Autoscaling Instance"
	var template *openapi.Appliance
	r := make([]openapi.Appliance, 0)
	for _, a := range appliances {
		if util.InSlice("template", a.GetTags()) && !a.GetActivated() {
			template = &a
		}
		if v, ok := a.GetGatewayOk(); ok && v.GetEnabled() && strings.Contains(a.GetName(), autoscalePrefix) {
			r = append(r, a)
		}
	}
	return template, r
}

// FilterAppliances returns the appliances kept by the filter and the ones
// removed by it, both sorted according to orderBy.
func FilterAppliances(appliances []openapi.Appliance, f filter.Filter, orderBy []string, descending bool) ([]openapi.Appliance, []openapi.Appliance, error) {
	include, exclude, err := filter.Apply(appliances, f, matchAppliance)
	if err != nil {
		return nil, nil, err
	}

	var errs *multierror.Error
	include, err = orderAppliances(include, orderBy, descending)
	if err != nil {
		errs = multierror.Append(errs, err)
	}
	exclude, err = orderAppliances(exclude, orderBy, descending)
	if err != nil {
		errs = multierror.Append(errs, err)
	}

	return include, exclude, errs.ErrorOrNil()
}

func AppendUniqueAppliance(appliances []openapi.Appliance, appliance openapi.Appliance) []openapi.Appliance {
	filteredAppliances := make([]openapi.Appliance, len(appliances))
	copy(filteredAppliances, appliances)

	appID := appliance.GetId()
	inFiltered := []string{}
	for _, a := range filteredAppliances {
		inFiltered = append(inFiltered, a.GetId())
	}
	if !util.InSlice(appID, inFiltered) {
		filteredAppliances = append(filteredAppliances, appliance)
	}

	return filteredAppliances
}

func matchAppliance(a openapi.Appliance, t filter.Term) (bool, error) {
	switch t.Key {
	case "name":
		return t.Match(a.GetName()), nil
	case "id":
		return t.Match(a.GetId()), nil
	case "tags", "tag":
		return t.MatchAny(a.GetTags()), nil
	case "version":
		return t.Match(fmt.Sprintf("%d", a.GetVersion())), nil
	case "hostname", "host":
		return t.Match(a.GetHostname()), nil
	case "active", "activated":
		return t.MatchBool(a.GetActivated())
	case "site", "site-id":
		return t.Match(a.GetSite()), nil
	case "function":
		return t.MatchAnyFold(GetActiveFunctions(a)), nil
	default:
		return false, filter.ErrUnknownKey
	}
}

func orderAppliances(appliances []openapi.Appliance, orderBy []string, descending bool) ([]openapi.Appliance, error) {
	var errs *multierror.Error
	// reverse loop the slice to prioritize the ordering. First entered has priority
	for i := len(orderBy) - 1; i >= 0; i-- {
		switch strings.ToLower(orderBy[i]) {
		case "name":
			sort.SliceStable(appliances, func(i, j int) bool { return appliances[i].GetName() < appliances[j].GetName() })
		case "id":
			sort.SliceStable(appliances, func(i, j int) bool { return appliances[i].GetId() < appliances[j].GetId() })
		case "site-id":
			sort.SliceStable(appliances, func(i, j int) bool { return appliances[i].GetSite() < appliances[j].GetSite() })
		case "site-name", "site":
			sort.SliceStable(appliances, func(i, j int) bool { return appliances[i].GetSiteName() < appliances[j].GetSiteName() })
		case "hostname", "host":
			sort.SliceStable(appliances, func(i, j int) bool { return appliances[i].GetHostname() < appliances[j].GetHostname() })
		case "activated", "active":
			sort.SliceStable(appliances, func(i, j int) bool {
				return appliances[i].GetActivated() && appliances[i].GetActivated() != appliances[j].GetActivated()
			})
		default:
			errs = multierror.Append(errs, fmt.Errorf("keyword not sortable: %s", orderBy[i]))
		}
	}
	if descending {
		return util.Reverse(appliances), errs.ErrorOrNil()
	}
	return appliances, errs.ErrorOrNil()
}

// FilterApplianceStats returns the appliance stats kept by the filter and the
// ones removed by it, both sorted according to orderBy.
func FilterApplianceStats(stats []openapi.ApplianceWithStatus, f filter.Filter, orderBy []string, descending bool) ([]openapi.ApplianceWithStatus, []openapi.ApplianceWithStatus, error) {
	include, exclude, err := filter.Apply(stats, f, matchApplianceStats)
	if err != nil {
		return nil, nil, err
	}

	var errs *multierror.Error
	include, err = orderApplianceStats(include, orderBy, descending)
	if err != nil {
		errs = multierror.Append(errs, err)
	}
	exclude, err = orderApplianceStats(exclude, orderBy, descending)
	if err != nil {
		errs = multierror.Append(errs, err)
	}

	return include, exclude, errs.ErrorOrNil()
}

func matchApplianceStats(s openapi.ApplianceWithStatus, t filter.Term) (bool, error) {
	switch t.Key {
	case "name":
		return t.Match(s.GetName()), nil
	case "id":
		return t.Match(s.GetId()), nil
	case "status":
		return t.Match(s.GetStatus()), nil
	case "state":
		return t.Match(s.GetState()), nil
	case "function":
		return t.MatchAnyFold(strings.Split(ApplianceActiveFunctions(s), ",")), nil
	default:
		return false, filter.ErrUnknownKey
	}
}

func orderApplianceStats(stats []openapi.ApplianceWithStatus, orderBy []string, descending bool) ([]openapi.ApplianceWithStatus, error) {
	var errs *multierror.Error
	for i := len(orderBy) - 1; i >= 0; i-- {
		switch strings.ToLower(orderBy[i]) {
		case "name":
			sort.SliceStable(stats, func(i, j int) bool { return stats[i].GetName() < stats[j].GetName() })
		case "disk":
			sort.SliceStable(stats, func(i, j int) bool { return stats[i].GetDisk() < stats[j].GetDisk() })
		case "mem", "memory":
			sort.SliceStable(stats, func(i, j int) bool { return stats[i].GetMemory() < stats[j].GetMemory() })
		case "cpu":
			sort.SliceStable(stats, func(i, j int) bool { return stats[i].GetCpu() < stats[j].GetCpu() })
		case "version":
			sort.SliceStable(stats, func(i, j int) bool { return stats[i].GetVersion() < stats[j].GetVersion() })
		case "net-in":
			sort.SliceStable(stats, func(i, j int) bool {
				inet := stats[i].GetDetails().Network.GetDetails()[stats[i].GetDetails().Network.GetBusiestNic()]
				jnet := stats[j].GetDetails().Network.GetDetails()[stats[j].GetDetails().Network.GetBusiestNic()]
				irx := inet.GetRxSpeed()
				jrx := jnet.GetRxSpeed()
				return irx < jrx
			})
		case "net-out":
			sort.SliceStable(stats, func(i, j int) bool {
				inet := stats[i].GetDetails().Network.GetDetails()[stats[i].GetDetails().Network.GetBusiestNic()]
				jnet := stats[j].GetDetails().Network.GetDetails()[stats[j].GetDetails().Network.GetBusiestNic()]
				itx := inet.GetTxSpeed()
				jtx := jnet.GetTxSpeed()
				return itx < jtx
			})
		case "function":
			sort.SliceStable(stats, func(i, j int) bool {
				return applianceFunctionsToString(stats[i].GetFunctions()) < applianceFunctionsToString(stats[j].GetFunctions())
			})
		case "status":
			sort.SliceStable(stats, func(i, j int) bool { return stats[i].GetStatus() < stats[j].GetStatus() })
		case "sessions":
			sort.SliceStable(stats, func(i, j int) bool { return stats[i].GetNumberOfSessions() < stats[j].GetNumberOfSessions() })
		default:
			errs = multierror.Append(errs, fmt.Errorf("keyword not sortable: %s", orderBy[i]))
		}
	}
	if descending {
		return util.Reverse(stats), errs.ErrorOrNil()
	}
	return stats, errs.ErrorOrNil()
}

func applianceFunctionsToString(functions []openapi.ApplianceFunction) string {
	var functionStrings []string
	for _, function := range functions {
		functionStrings = append(functionStrings, string(function))
	}
	return strings.Join(functionStrings, ",")
}

func ApplianceActiveFunctions(s openapi.ApplianceWithStatus) string {
	functions := make([]string, 0)
	if v, ok := s.GetLogServerOk(); ok {
		if v.GetEnabled() {
			functions = append(functions, FunctionLogServer)
		}
	}
	if v, ok := s.GetLogForwarderOk(); ok {
		if v.GetEnabled() {
			functions = append(functions, FunctionLogForwarder)
		}
	}
	if v, ok := s.GetControllerOk(); ok {
		if v.GetEnabled() {
			functions = append(functions, FunctionController)
		}
	}
	if v, ok := s.GetConnectorOk(); ok {
		if v.GetEnabled() {
			functions = append(functions, FunctionConnector)
		}
	}
	if v, ok := s.GetGatewayOk(); ok {
		if v.GetEnabled() {
			functions = append(functions, FunctionGateway)
		}
	}
	if v, ok := s.GetPortalOk(); ok {
		if v.GetEnabled() {
			functions = append(functions, FunctionPortal)
		}
	}
	if v, ok := s.GetMetricsAggregatorOk(); ok {
		if v.GetEnabled() {
			functions = append(functions, FunctionMetricsAggregator)
		}
	}
	if v, ok := s.GetTelemetryAggregatorOk(); ok {
		if v.GetEnabled() {
			functions = append(functions, FunctionTelemetryAggregator)
		}
	}
	if v, ok := s.GetConnectionBrokerOk(); ok {
		if v.GetEnabled() {
			functions = append(functions, FunctionConnectionBroker)
		}
	}
	return strings.Join(functions, ", ")
}

func orderApplianceFiles(files []openapi.File, orderBy []string, descending bool) ([]openapi.File, error) {
	var errs *multierror.Error
	for i := len(orderBy) - 1; i >= 0; i-- {
		switch strings.ToLower(orderBy[i]) {
		case "name":
			sort.SliceStable(files, func(i, j int) bool { return files[i].GetName() < files[j].GetName() })
		case "status":
			sort.SliceStable(files, func(i, j int) bool { return files[i].GetStatus() < files[j].GetStatus() })
		case "failure-reason":
			sort.SliceStable(files, func(i, j int) bool { return files[i].GetFailureReason() < files[j].GetFailureReason() })
		case "creation-time", "created":
			sort.SliceStable(files, func(i, j int) bool {
				iTime := files[i].GetCreationTime()
				jTime := files[j].GetCreationTime()
				return iTime.Before(jTime)
			})
		case "last-modified", "modified":
			sort.SliceStable(files, func(i, j int) bool {
				iTime := files[i].GetLastModifiedTime()
				jTime := files[j].GetLastModifiedTime()
				return iTime.Before(jTime)
			})
		case "checksum":
			sort.SliceStable(files, func(i, j int) bool { return files[i].GetChecksum() < files[j].GetChecksum() })
		default:
			errs = multierror.Append(errs, fmt.Errorf("keyword not sortable: %s", orderBy[i]))
		}
	}
	if descending {
		return util.Reverse(files), errs.ErrorOrNil()
	}
	return files, errs.ErrorOrNil()
}

const (
	statControllerReady string = "controller_ready"
	statApplianceReady  string = "appliance_ready"

	// https://github.com/appgate/sdp-api-specification/blob/94d8f7970cd025c8cf92b4560c1a9a0595d66133/dashboard.yml#L477-L483
	statusHealthy      string = "healthy"
	statusBusy         string = "busy"
	statusWarning      string = "warning"
	statusError        string = "error"
	statusNotAvailable string = "n/a"
	statusOffline      string = "offline"
)

var StatReady = []string{
	statControllerReady,
	statApplianceReady,
}

var StatusNotBusy = []string{
	statusHealthy,
	statusWarning,
	statusError,
	statusNotAvailable,
	statusOffline,
}

// StatsIsOnline will return true if the Controller reports the appliance to be online in a valid status
func StatsIsOnline(s openapi.ApplianceWithStatus) bool {
	// from appliance 6.0, 'online' field has been removed in favour for status
	if util.InSlice(s.GetStatus(), []string{statusNotAvailable, statusOffline}) {
		return false
	}
	// unknown or empty status will report appliance as offline.
	return util.InSlice(s.GetStatus(), []string{statusHealthy, statusBusy, statusWarning, statusError})
}

func PrettyBytes(v float64) string {
	for _, unit := range []string{"", "K", "M", "G", "T", "P", "E", "Z"} {
		if math.Abs(float64(v)) < 1024.0 {
			return fmt.Sprintf("%.2f%sB", v, unit)
		}
		v /= 1024.0
	}
	return fmt.Sprintf("%.2fYB", v)
}

type ManifestConfig struct {
	MediaType string
	Size      int
	Digest    string
}
type DockerManifest struct {
	SchemaVersion int
	MediaType     string
	Config        ManifestConfig
	Layers        []ManifestConfig
}

type ImageJSON struct {
	Image string `json:"image"`
}

type fileEntry struct {
	r    *os.File
	path string
	err  error
}

type imageBundleArgs struct {
	ctx           context.Context
	client        *http.Client
	bundleName    string
	fileEntryChan chan<- fileEntry
	wg            *sync.WaitGroup
	ciMode        bool
	registry      *url.URL
	token         *string
	image         string
	tag           string
	progress      *tui.Progress
}

func DownloadDockerBundles(ctx context.Context, p *tui.Progress, client *http.Client, path string, registry *url.URL, images map[string]string, ciMode bool) (*os.File, error) {
	// Create zip-archive
	dir := filepath.Dir(path)
	if ok, err := util.FileExists(dir); err == nil && !ok {
		os.MkdirAll(dir, os.ModePerm)
	} else if err != nil {
		return nil, err
	}
	archive, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	zipWriter := zip.NewWriter(archive)
	defer zipWriter.Close()

	log.Info("downloading image layers for ", filepath.Base(path))
	fileEntryChan := make(chan fileEntry)
	var wg sync.WaitGroup
	wg.Add(len(images))
	var token *string
	if registry.Host == "public.ecr.aws" {
		token, err = getPublicECRToken(client, images)
		if err != nil {
			return nil, err
		}
	}
	for image, tag := range images {
		go func(image, tag string) {
			args := imageBundleArgs{
				ctx:           ctx,
				client:        client,
				bundleName:    filepath.Base(path),
				ciMode:        ciMode,
				registry:      registry,
				token:         token,
				image:         image,
				tag:           tag,
				progress:      p,
				fileEntryChan: fileEntryChan,
				wg:            &wg,
			}
			downloadDockerImageBundle(args)
		}(image, tag)
	}

	go func(wg *sync.WaitGroup, ch chan fileEntry) {
		wg.Wait()
		close(ch)
	}(&wg, fileEntryChan)

	var errs *multierror.Error
	for v := range fileEntryChan {
		if v.err != nil {
			errs = multierror.Append(errs, v.err)
			continue
		}
		fb, err := zipWriter.Create(v.path)
		if err != nil {
			errs = multierror.Append(errs, err)
			continue
		}
		f, err := os.Open(v.r.Name())
		if err != nil {
			errs = multierror.Append(errs, err)
			continue
		}
		size, err := io.Copy(fb, f)
		if err != nil {
			errs = multierror.Append(errs, err)
			continue
		}
		f.Close()
		os.Remove(f.Name())
		log.WithField("path", v.path).WithField("size", size).Debug("wrote layer")
	}

	return archive, errs.ErrorOrNil()
}

func getPublicECRToken(client *http.Client, images map[string]string) (*string, error) {
	type ecrToken struct {
		Token string
	}
	params := []string{"service=public.ecr.aws"}
	for image := range images {
		params = append(params, fmt.Sprintf("scope=repository:appgate-sdp/%s:pull", image))
	}
	res, err := client.Get(fmt.Sprintf("https://public.ecr.aws/token/?%s", strings.Join(params, "&")))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, err
	}
	var token ecrToken
	if err := json.NewDecoder(res.Body).Decode(&token); err != nil {
		return nil, err
	}
	if len(token.Token) <= 0 {
		return nil, fmt.Errorf("public ECR token is empty")
	}
	return &token.Token, nil
}

// Image bundle should contain the following artifacts:
// - Manifest (<tag>.json)
// - Config (<digest>.json)
// - Repository/Image/Tag (image.json)
// - Layers (<layer-digest>.tar.gz)
func downloadDockerImageBundle(args imageBundleArgs) {
	defer args.wg.Done()
	headers := map[string]string{
		"Accept":       "application/vnd.docker.distribution.manifest.v2+json",
		"Content-Type": "application/json",
	}
	if args.token != nil {
		headers["Authorization"] = fmt.Sprintf("Bearer %s", *args.token)
	}

	var username, password string
	if u := os.Getenv("SDPCTL_DOCKER_REGISTRY_USERNAME"); len(u) > 0 {
		username = u
	}
	if p := os.Getenv("SDPCTL_DOCKER_REGISTRY_PASSWORD"); len(p) > 0 {
		password = p
	}
	// use basic auth if username and password is set
	if len(username) > 0 && len(password) > 0 {
		auth := username + ":" + password
		headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(auth))
	}

	requestRetry := func(client *http.Client, req *http.Request) (*http.Response, error) {
		return backoff.RetryWithData(func() (*http.Response, error) {
			res, err := client.Do(req)
			if err != nil {
				return nil, backoff.Permanent(err)
			}
			if res.StatusCode != http.StatusOK {
				if res.StatusCode == http.StatusNotFound {
					return nil, backoff.Permanent(errors.New("image bundle not found"))
				}
				return nil, fmt.Errorf("Received %s status", res.Status)
			}
			return res, nil
		}, backoff.NewExponentialBackOff())
	}

	createTempFile := func(body io.Reader, tmpFolder string) (*os.File, error) {
		tmpDir := os.TempDir() + "/" + tmpFolder
		if err := os.MkdirAll(tmpDir, os.ModePerm); err != nil {
			return nil, err
		}
		file, err := os.CreateTemp(tmpDir, "")
		if err != nil {
			return nil, err
		}
		defer file.Close()
		if _, err := io.Copy(file, body); err != nil {
			return nil, err
		}
		return file, nil
	}

	// Download the image manifest
	// See https://github.com/distribution/distribution/blob/main/docs/spec/manifest-v2-2.md#image-manifest-field-descriptions
	manifestURL := fmt.Sprintf("%s://%s%s/%s/manifests/%s", args.registry.Scheme, args.registry.Host, prependString(args.registry.Path, "/v2"), args.image, args.tag)
	manifestReq, err := http.NewRequestWithContext(args.ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		args.fileEntryChan <- fileEntry{err: err}
		return
	}
	for k, v := range headers {
		manifestReq.Header.Set(k, v)
	}
	manifestRes, err := requestRetry(args.client, manifestReq)
	if err != nil {
		args.fileEntryChan <- fileEntry{err: fmt.Errorf("failed to fetch image manifest: %w\nURL was: %q", err, manifestURL)}
		return
	}
	defer manifestRes.Body.Close()

	manifestFile, err := createTempFile(manifestRes.Body, args.bundleName)
	if err != nil {
		args.fileEntryChan <- fileEntry{err: fmt.Errorf("failed to create temporary file: %w", err)}
		return
	}

	tmpManifest, err := os.Open(manifestFile.Name())
	if err != nil {
		args.fileEntryChan <- fileEntry{err: err}
		return
	}
	manifestBuf := &bytes.Buffer{}
	if _, err := io.Copy(manifestBuf, tmpManifest); err != nil {
		args.fileEntryChan <- fileEntry{err: err}
		return
	}
	JSONManifest := DockerManifest{}
	if err := json.Unmarshal(manifestBuf.Bytes(), &JSONManifest); err != nil {
		args.fileEntryChan <- fileEntry{err: err}
		return
	}
	tmpManifest.Close()

	// <tag>.json
	args.fileEntryChan <- fileEntry{
		path: fmt.Sprintf("%s/%s.json", args.image, args.tag),
		r:    manifestFile,
	}

	// Download the container image configuration
	// See https://github.com/opencontainers/image-spec/blob/main/config.md
	ImageID := JSONManifest.Config.Digest
	configURL := fmt.Sprintf("%s://%s%s/%s/blobs/%s", args.registry.Scheme, args.registry.Host, prependString(args.registry.Path, "/v2"), args.image, ImageID)
	configReq, err := http.NewRequestWithContext(args.ctx, http.MethodGet, configURL, nil)
	if err != nil {
		args.fileEntryChan <- fileEntry{err: err}
		return
	}
	for k, v := range headers {
		configReq.Header.Set(k, v)
	}
	configRes, err := requestRetry(args.client, configReq)
	if err != nil {
		args.fileEntryChan <- fileEntry{err: fmt.Errorf("failed to fetch image config: %w", err)}
		return
	}
	defer configRes.Body.Close()

	configFile, err := createTempFile(configRes.Body, args.bundleName)
	if err != nil {
		args.fileEntryChan <- fileEntry{err: err}
		return
	}
	// <digest>.json
	args.fileEntryChan <- fileEntry{
		path: fmt.Sprintf("%s/%s.json", args.image, strings.Replace(ImageID, "sha256:", "", 1)),
		r:    configFile,
	}

	// Create image.json
	// It provides repository/image/tag information for arc
	// Example: { "image": "docker-registry-url:5001/aitorbot:latest" }
	imageJSON := ImageJSON{
		Image: fmt.Sprintf("%s%s/%s:%s", args.registry.Host, args.registry.Path, args.image, args.tag),
	}
	ibytes, err := json.Marshal(imageJSON)
	if err != nil {
		args.fileEntryChan <- fileEntry{err: err}
		return
	}
	imageFile, err := createTempFile(bytes.NewReader(ibytes), args.bundleName)
	if err != nil {
		args.fileEntryChan <- fileEntry{err: err}
		return
	}
	args.fileEntryChan <- fileEntry{
		path: fmt.Sprintf("%s/image.json", args.image),
		r:    imageFile,
	}

	// Download .tar.gz file containing the layers of the image
	// Layers are stored in the blob portion of the registry, keyed by digest
	// See https://docs.docker.com/registry/spec/api/#pulling-a-layer
	g, ctx := errgroup.WithContext(args.ctx)
	for _, l := range JSONManifest.Layers {
		digest := l.Digest
		g.Go(func() error {
			layerHash := strings.Replace(digest, "sha256:", "", 1)
			f := layerHash + ".tar.gz"
			layerURL := fmt.Sprintf("%s://%s%s/%s/blobs/%s", args.registry.Scheme, args.registry.Host, prependString(args.registry.Path, "/v2"), args.image, digest)
			layerReq, err := http.NewRequestWithContext(ctx, http.MethodGet, layerURL, nil)
			if err != nil {
				return err
			}
			for k, v := range headers {
				layerReq.Header.Set(k, v)
			}
			layerLog := log.WithField("layer", layerHash)
			layerLog.Info("downloading image layer")
			layerRes, err := requestRetry(args.client, layerReq)
			if err != nil {
				return fmt.Errorf("failed to fetch image layer: %w", err)
			}
			defer layerRes.Body.Close()

			bodyReader := layerRes.Body
			if args.progress != nil {
				size := layerRes.ContentLength
				bodyReader = args.progress.FileDownloadProgress("downloading layer "+f[0:11], "downloaded", size, 25, bodyReader, mpb.BarRemoveOnComplete())
			}

			layerName := fmt.Sprintf("%s/%s", args.image, f)
			layerTempFile, err := createTempFile(bodyReader, args.bundleName)
			if err != nil {
				return err
			}
			args.fileEntryChan <- fileEntry{
				path: layerName,
				r:    layerTempFile,
			}
			layerLog.Info("download finished")
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		args.fileEntryChan <- fileEntry{err: err}
	}
}

func prependString(s, pre string) string {
	if !strings.HasPrefix(s, pre) {
		return pre + s
	}
	return s
}
