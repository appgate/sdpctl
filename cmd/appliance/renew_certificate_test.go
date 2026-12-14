package appliance

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Netflix/go-expect"
	"github.com/appgate/sdp-api-client-go/api/v25/openapi"
	"github.com/appgate/sdpctl/pkg/appliance"
	"github.com/appgate/sdpctl/pkg/configuration"
	"github.com/appgate/sdpctl/pkg/factory"
	"github.com/appgate/sdpctl/pkg/httpmock"
	"github.com/appgate/sdpctl/pkg/prompt"
	pseudotty "github.com/creack/pty"
	"github.com/hinshun/vt10x"
)

func TestRenewCertificate(t *testing.T) {
	const (
		controllerID   = "4c07bc67-57ea-42dd-b702-c2d6c45419fc"
		controllerName = "controller-4c07bc67-57ea-42dd-b702-c2d6c45419fc-site1"
		gatewayID      = "ee639d70-e075-4f01-596b-930d5f24f569"
		gatewayName    = "gateway-da0375f6-0b28-4248-bd54-a933c4c39008-site1"
	)

	testCases := []struct {
		desc     string
		args     []string
		tty      bool
		askStubs func(*prompt.PromptStubber)
		failOn   string // appliance ID whose change fails
		wantErr  *regexp.Regexp
		want     *regexp.Regexp
		renewed  int32
	}{
		{
			desc: "prompt selects both",
			tty:  true,
			askStubs: func(s *prompt.PromptStubber) {
				s.StubPrompt("select appliances to renew certificate:").AnswerWith([]string{
					controllerName + " ( Controller )",
					gatewayName + " ( Gateway )",
				})
				s.StubOne(true)
			},
			want:    regexp.MustCompile(`(?s)Renewed certificate on controller.*Renewed certificate on gateway`),
			renewed: 2,
		},
		{
			desc:    "argument without tty",
			args:    []string{gatewayName},
			want:    regexp.MustCompile(`Renewed certificate on gateway`),
			renewed: 1,
		},
		{
			desc:    "argument must match the full name",
			args:    []string{"gateway"},
			wantErr: regexp.MustCompile(`no appliance named "gateway"`),
		},
		{
			desc:    "unknown name renews nothing",
			args:    []string{gatewayName, "gatway-2"},
			wantErr: regexp.MustCompile(`no appliance named "gatway-2"`),
		},
		{
			desc:    "names cannot be combined with filters",
			args:    []string{gatewayName, "--all"},
			wantErr: regexp.MustCompile(`cannot be combined`),
		},
		{
			desc:    "include filter uses regex",
			args:    []string{"--include", "function=gateway"},
			want:    regexp.MustCompile(`Renewed certificate on gateway`),
			renewed: 1,
		},
		{
			desc:    "no selection without tty",
			wantErr: regexp.MustCompile(`No appliances selected`),
		},
		{
			desc:    "failure is reported and the rest continue",
			args:    []string{"--all"},
			failOn:  controllerID,
			wantErr: regexp.MustCompile(`failed on 1 of 2 appliances`),
			want:    regexp.MustCompile(`(?s)Failed to renew certificate on controller.*Renewed certificate on gateway`),
			renewed: 2,
		},
	}
	for _, tt := range testCases {
		t.Run(tt.desc, func(t *testing.T) {
			var inFlight, renewed atomic.Int32
			registry := httpmock.NewRegistry(t)
			registry.Register("/admin/appliances", httpmock.JSONResponse("../../pkg/appliance/fixtures/appliance_list.json"))
			registry.Register("/admin/appliances/status", httpmock.JSONResponse("../../pkg/appliance/fixtures/stats_appliance_6.5.0.json"))
			for _, id := range []string{controllerID, gatewayID} {
				id := id
				changeID := "c-" + id
				registry.Register("/admin/appliances/"+id+"/renew-certificate", func(w http.ResponseWriter, r *http.Request) {
					if inFlight.Add(1) != 1 {
						t.Errorf("renewal of %s started while another renewal was running", id)
					}
					renewed.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					fmt.Fprintf(w, `{"id": %q}`, changeID)
				})
				registry.Register("/admin/appliances/"+id+"/change/"+changeID, func(w http.ResponseWriter, r *http.Request) {
					result := "success"
					if id == tt.failOn {
						result = "failure"
					}
					inFlight.Add(-1)
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"id": %q, "result": %q, "status": "completed"}`, changeID, result)
				})
			}
			defer registry.Teardown()
			registry.Serve()

			pty, tty, err := pseudotty.Open()
			if err != nil {
				t.Fatalf("failed to open pseudotty: %v", err)
			}
			term := vt10x.New(vt10x.WithWriter(tty))
			c, err := expect.NewConsole(expect.WithStdin(pty), expect.WithStdout(term), expect.WithCloser(pty, tty))
			if err != nil {
				t.Fatalf("failed to create console: %v", err)
			}
			defer c.Close()

			stdout := &bytes.Buffer{}
			f := &factory.Factory{
				Config:      &configuration.Config{URL: fmt.Sprintf("http://localhost:%d", registry.Port)},
				IOOutWriter: stdout,
				Stdin:       pty,
				StdErr:      pty,
			}
			if !tt.tty {
				f.Stdin = io.NopCloser(&bytes.Buffer{})
				f.StdErr = &bytes.Buffer{}
			}
			f.BaseURL = func() string { return f.Config.URL + "/admin" }
			f.APIClient = func(c *configuration.Config) (*openapi.APIClient, error) { return registry.Client, nil }
			f.Appliance = func(c *configuration.Config) (*appliance.Appliance, error) {
				return &appliance.Appliance{APIClient: registry.Client, HTTPClient: registry.Client.GetConfig().HTTPClient}, nil
			}

			stubber, teardown := prompt.InitStubbers(t)
			defer teardown()
			if tt.askStubs != nil {
				tt.askStubs(stubber)
			}

			cmd := NewApplianceCmd(f)
			cmd.PersistentFlags().Bool("no-interactive", false, "")
			cmd.SetArgs(append([]string{"renew-certificate"}, tt.args...))
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)

			_, err = cmd.ExecuteC()
			if tt.wantErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErr != nil && (err == nil || !tt.wantErr.MatchString(err.Error())) {
				t.Fatalf("want error %q, got %v", tt.wantErr, err)
			}
			if tt.want != nil && !tt.want.MatchString(stdout.String()) {
				t.Fatalf("want output %q, got %s", tt.want, stdout.String())
			}
			if got := renewed.Load(); got != tt.renewed {
				t.Fatalf("want %d renewals, got %d", tt.renewed, got)
			}
		})
	}
}

func TestCurrentControllerLast(t *testing.T) {
	app := func(id, hostname string) openapi.Appliance {
		a := openapi.Appliance{Id: openapi.PtrString(id), Hostname: hostname}
		return a
	}
	got := currentControllerLast([]openapi.Appliance{
		app("1", "a.example"), app("2", "ctrl.example"), app("3", "b.example"),
	}, "CTRL.example")
	var ids []string
	for _, a := range got {
		ids = append(ids, a.GetId())
	}
	if want := "1,3,2"; strings.Join(ids, ",") != want {
		t.Fatalf("want order %s, got %v", want, ids)
	}
	if got := currentControllerLast([]openapi.Appliance{app("1", "a.example")}, "other"); len(got) != 1 {
		t.Fatalf("no current controller should keep the list, got %v", got)
	}
}

func TestSelectByName(t *testing.T) {
	a := openapi.Appliance{Id: openapi.PtrString("1"), Name: "a"}
	b := openapi.Appliance{Id: openapi.PtrString("2"), Name: "b"}
	all := []openapi.Appliance{a, b}
	online := []openapi.Appliance{a}

	got, err := selectByName(all, online, []string{"a", "a"})
	if err != nil || len(got) != 1 {
		t.Fatalf("want one appliance, got %v, %v", got, err)
	}
	if _, err := selectByName(all, online, []string{"a", "b"}); err == nil || !strings.Contains(err.Error(), `appliance "b" is offline`) {
		t.Fatalf("want offline error, got %v", err)
	}
}
