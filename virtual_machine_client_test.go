package chalk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	directvmv1 "github.com/chalk-ai/chalk-go/gen/chalk/directvm/v1"
	"github.com/chalk-ai/chalk-go/gen/chalk/directvm/v1/directvmv1connect"
	"github.com/chalk-ai/chalk-go/gen/chalk/server/v1/serverv1connect"
	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const (
	vmProvisioning = directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_PROVISIONING
	vmRunning      = directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_RUNNING
	vmFailed       = directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_FAILED
	vmStopping     = directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_STOPPING
	vmStopped      = directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_STOPPED
	vmStarting     = directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_STARTING
)

// fakeVirtualMachines returns one VM per status in turn, then repeats the last.
type fakeVirtualMachines struct {
	mu          sync.Mutex
	unavailable int
	statuses    []directvmv1.VirtualMachineStatus
	launches    []*directvmv1.LaunchVirtualMachineRequest
	lists       []*directvmv1.ListVirtualMachinesRequest
	ports       *directvmv1.SetVirtualMachinePortsRequest
	deleted     string
	headers     http.Header
}

func (f *fakeVirtualMachines) LaunchVirtualMachine(
	_ context.Context,
	req *connect.Request[directvmv1.LaunchVirtualMachineRequest],
) (*connect.Response[directvmv1.LaunchVirtualMachineResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.launches = append(f.launches, req.Msg)
	f.headers = req.Header().Clone()
	if f.unavailable > 0 {
		f.unavailable--
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("try again"))
	}
	return connect.NewResponse(&directvmv1.LaunchVirtualMachineResponse{
		VirtualMachine: &directvmv1.VirtualMachine{Id: "vm-1", Spec: req.Msg.Spec, Status: vmProvisioning},
	}), nil
}

func (f *fakeVirtualMachines) GetVirtualMachine(
	_ context.Context,
	req *connect.Request[directvmv1.GetVirtualMachineRequest],
) (*connect.Response[directvmv1.GetVirtualMachineResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.statuses) == 0 {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such virtual machine"))
	}
	status := f.statuses[0]
	if len(f.statuses) > 1 {
		f.statuses = f.statuses[1:]
	}
	return connect.NewResponse(&directvmv1.GetVirtualMachineResponse{
		VirtualMachine: &directvmv1.VirtualMachine{Id: req.Msg.Id, Status: status, Message: "a reason"},
	}), nil
}

func (f *fakeVirtualMachines) ListVirtualMachines(
	_ context.Context,
	req *connect.Request[directvmv1.ListVirtualMachinesRequest],
) (*connect.Response[directvmv1.ListVirtualMachinesResponse], error) {
	f.lists = append(f.lists, req.Msg)
	if req.Msg.GetPageToken() == "page-2" {
		return connect.NewResponse(&directvmv1.ListVirtualMachinesResponse{
			VirtualMachines: []*directvmv1.VirtualMachine{{Id: "vm-3"}},
		}), nil
	}
	return connect.NewResponse(&directvmv1.ListVirtualMachinesResponse{
		VirtualMachines: []*directvmv1.VirtualMachine{{Id: "vm-1"}, {Id: "vm-2"}},
		NextPageToken:   proto.String("page-2"),
	}), nil
}

func (f *fakeVirtualMachines) SetVirtualMachinePorts(
	_ context.Context,
	req *connect.Request[directvmv1.SetVirtualMachinePortsRequest],
) (*connect.Response[directvmv1.SetVirtualMachinePortsResponse], error) {
	f.ports = req.Msg
	return connect.NewResponse(&directvmv1.SetVirtualMachinePortsResponse{
		VirtualMachine: &directvmv1.VirtualMachine{Id: req.Msg.Id, Ports: req.Msg.Ports, SshClosed: req.Msg.SshClosed},
	}), nil
}

func (f *fakeVirtualMachines) StopVirtualMachine(
	_ context.Context,
	req *connect.Request[directvmv1.StopVirtualMachineRequest],
) (*connect.Response[directvmv1.StopVirtualMachineResponse], error) {
	return connect.NewResponse(&directvmv1.StopVirtualMachineResponse{
		VirtualMachine: &directvmv1.VirtualMachine{Id: req.Msg.Id, Status: vmStopping},
	}), nil
}

func (f *fakeVirtualMachines) StartVirtualMachine(
	_ context.Context,
	req *connect.Request[directvmv1.StartVirtualMachineRequest],
) (*connect.Response[directvmv1.StartVirtualMachineResponse], error) {
	return connect.NewResponse(&directvmv1.StartVirtualMachineResponse{
		VirtualMachine: &directvmv1.VirtualMachine{Id: req.Msg.Id, Status: vmStarting},
	}), nil
}

func (f *fakeVirtualMachines) DeleteVirtualMachine(
	_ context.Context,
	req *connect.Request[directvmv1.DeleteVirtualMachineRequest],
) (*connect.Response[directvmv1.DeleteVirtualMachineResponse], error) {
	if f.deleted == req.Msg.Id {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such virtual machine"))
	}
	f.deleted = req.Msg.Id
	return connect.NewResponse(&directvmv1.DeleteVirtualMachineResponse{}), nil
}

func newTestVirtualMachineClient(t *testing.T, fake *fakeVirtualMachines) VirtualMachineClient {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(serverv1connect.NewAuthServiceHandler(&computeAuthHandler{}))
	mux.Handle(directvmv1connect.NewDirectVmServiceHandler(fake))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	client, err := NewVirtualMachineClient(t.Context(), &ClientConfig{
		ClientId:      "client-id",
		ClientSecret:  "client-secret",
		ApiServer:     server.URL,
		EnvironmentId: "test-env",
	})
	require.NoError(t, err)
	return client
}

func TestLaunchVirtualMachineReusesItsRequestIDOnRetry(t *testing.T) {
	fake := &fakeVirtualMachines{unavailable: 1}
	client := newTestVirtualMachineClient(t, fake)
	params := LaunchVirtualMachineParams{
		Spec: &directvmv1.VirtualMachineSpec{NodeId: "node-1", GpuCount: proto.Uint32(0)},
	}

	vm, err := client.LaunchVirtualMachine(t.Context(), params)
	require.NoError(t, err)
	require.Equal(t, "vm-1", vm.Id)
	require.Len(t, fake.launches, 2)
	require.NotEmpty(t, fake.launches[0].RequestId)
	require.Equal(t, fake.launches[0].RequestId, fake.launches[1].RequestId)
	require.Equal(t, "Bearer test-token", fake.headers.Get("Authorization"))
	require.Equal(t, "go-api", fake.headers.Get("X-Chalk-Server"))
	require.Equal(t, "test-env", fake.headers.Get("X-Chalk-Env-Id"))
	// An explicit 0 has to reach the server as 0, not as an absent field.
	require.NotNil(t, fake.launches[0].Spec.GpuCount)
	require.Zero(t, *fake.launches[0].Spec.GpuCount)

	_, err = client.LaunchVirtualMachine(t.Context(), params)
	require.NoError(t, err)
	require.NotEqual(t, fake.launches[0].RequestId, fake.launches[2].RequestId)

	params.RequestID = "mine"
	_, err = client.LaunchVirtualMachine(t.Context(), params)
	require.NoError(t, err)
	require.Equal(t, "mine", fake.launches[3].RequestId)
}

func TestLaunchVirtualMachineRequiresGPUCount(t *testing.T) {
	fake := &fakeVirtualMachines{}
	client := newTestVirtualMachineClient(t, fake)

	_, err := client.LaunchVirtualMachine(t.Context(), LaunchVirtualMachineParams{
		Spec: &directvmv1.VirtualMachineSpec{NodeId: "node-1"},
	})
	require.ErrorContains(t, err, "GpuCount is required")
	require.Empty(t, fake.launches)
}

func TestListVirtualMachinesPages(t *testing.T) {
	fake := &fakeVirtualMachines{}
	client := newTestVirtualMachineClient(t, fake)

	first, err := client.ListVirtualMachines(t.Context(), ListVirtualMachinesParams{})
	require.NoError(t, err)
	require.Len(t, first.VirtualMachines, 2)
	require.Equal(t, "page-2", first.GetNextPageToken())
	// The server's defaults apply only to absent fields.
	require.Nil(t, fake.lists[0].Limit)
	require.Nil(t, fake.lists[0].PageToken)

	last, err := client.ListVirtualMachines(t.Context(), ListVirtualMachinesParams{
		Limit:     2,
		PageToken: first.GetNextPageToken(),
	})
	require.NoError(t, err)
	require.Len(t, last.VirtualMachines, 1)
	require.Equal(t, "vm-3", last.VirtualMachines[0].Id)
	require.Empty(t, last.GetNextPageToken())
	require.Equal(t, uint32(2), fake.lists[1].GetLimit())
}

func TestSetVirtualMachinePortsReplacesPortsAndSSH(t *testing.T) {
	fake := &fakeVirtualMachines{}
	client := newTestVirtualMachineClient(t, fake)

	vm, err := client.SetVirtualMachinePorts(t.Context(), SetVirtualMachinePortsParams{
		ID:        "vm-1",
		Ports:     []*directvmv1.Port{{PublicPort: 8080, GuestPort: 80}},
		SSHClosed: true,
	})
	require.NoError(t, err)
	require.Equal(t, "vm-1", fake.ports.Id)
	require.Equal(t, uint32(8080), vm.Ports[0].PublicPort)
	require.True(t, vm.SshClosed)

	_, err = client.SetVirtualMachinePorts(t.Context(), SetVirtualMachinePortsParams{ID: "vm-1"})
	require.NoError(t, err)
	require.Empty(t, fake.ports.Ports)
	require.False(t, fake.ports.SshClosed)
}

func TestDeleteVirtualMachineAgainReturnsNotFound(t *testing.T) {
	client := newTestVirtualMachineClient(t, &fakeVirtualMachines{})

	require.NoError(t, client.DeleteVirtualMachine(t.Context(), "vm-1"))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(client.DeleteVirtualMachine(t.Context(), "vm-1")))
}

func TestStopAndStartVirtualMachine(t *testing.T) {
	client := newTestVirtualMachineClient(t, &fakeVirtualMachines{
		statuses: []directvmv1.VirtualMachineStatus{vmStopping, vmStopped, vmStarting, vmRunning},
	})
	wait := WaitForVirtualMachineParams{ID: "vm-1", PollInterval: time.Millisecond}

	vm, err := client.StopVirtualMachine(t.Context(), "vm-1")
	require.NoError(t, err)
	require.Equal(t, "vm-1", vm.Id)
	require.Equal(t, vmStopping, vm.Status)
	vm, err = client.WaitForVirtualMachine(t.Context(), wait)
	require.NoError(t, err)
	require.Equal(t, vmStopped, vm.Status)

	vm, err = client.StartVirtualMachine(t.Context(), "vm-1")
	require.NoError(t, err)
	require.Equal(t, vmStarting, vm.Status)
	vm, err = client.WaitForVirtualMachine(t.Context(), wait)
	require.NoError(t, err)
	require.Equal(t, vmRunning, vm.Status)
}

func TestWaitForVirtualMachine(t *testing.T) {
	wait := WaitForVirtualMachineParams{ID: "vm-1", PollInterval: time.Millisecond}

	t.Run("running", func(t *testing.T) {
		client := newTestVirtualMachineClient(t, &fakeVirtualMachines{
			statuses: []directvmv1.VirtualMachineStatus{vmProvisioning, vmProvisioning, vmRunning},
		})
		vm, err := client.WaitForVirtualMachine(t.Context(), wait)
		require.NoError(t, err)
		require.Equal(t, vmRunning, vm.Status)
	})

	t.Run("failed", func(t *testing.T) {
		client := newTestVirtualMachineClient(t, &fakeVirtualMachines{
			statuses: []directvmv1.VirtualMachineStatus{vmProvisioning, vmFailed},
		})
		vm, err := client.WaitForVirtualMachine(t.Context(), wait)
		require.ErrorContains(t, err, "virtual machine vm-1 failed: a reason")
		require.Equal(t, vmFailed, vm.GetStatus())
	})

	t.Run("timeout", func(t *testing.T) {
		client := newTestVirtualMachineClient(t, &fakeVirtualMachines{
			statuses: []directvmv1.VirtualMachineStatus{vmProvisioning},
		})
		wait := wait
		wait.Timeout = 200 * time.Millisecond
		vm, err := client.WaitForVirtualMachine(t.Context(), wait)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, "a reason")
		require.Equal(t, vmProvisioning, vm.GetStatus())
	})

	t.Run("canceled", func(t *testing.T) {
		client := newTestVirtualMachineClient(t, &fakeVirtualMachines{
			statuses: []directvmv1.VirtualMachineStatus{vmProvisioning},
		})
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(50*time.Millisecond, cancel)
		_, err := client.WaitForVirtualMachine(ctx, wait)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("not found", func(t *testing.T) {
		client := newTestVirtualMachineClient(t, &fakeVirtualMachines{})
		_, err := client.WaitForVirtualMachine(t.Context(), wait)
		require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	})
}
