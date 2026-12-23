package chalk

import (
	"context"
	"crypto/rand"
	"time"

	"connectrpc.com/connect"
	directvmv1 "github.com/chalk-ai/chalk-go/gen/chalk/directvm/v1"
	"github.com/chalk-ai/chalk-go/internal/ptr"
	"github.com/cockroachdb/errors"
)

const (
	defaultVirtualMachinePollInterval = 5 * time.Second
	defaultVirtualMachineWaitTimeout  = 20 * time.Minute
)

// VirtualMachineClient launches and manages whole virtual machines on dedicated
// hosts. They are separate from Chalk containers and sandboxes. Every call acts
// on the client's active environment.
//
// Private preview: this API must be enabled for your environment, and it can
// change or be removed in any release.
type VirtualMachineClient interface {
	// LaunchVirtualMachine requests a VM and returns while it is still
	// PROVISIONING. Use WaitForVirtualMachine to wait for it.
	//
	// An environment can have 100 VMs, 20 of them PROVISIONING. The error has code
	// connect.CodeResourceExhausted if there are more. A VM counts until it is
	// deleted, even if it failed.
	LaunchVirtualMachine(ctx context.Context, params LaunchVirtualMachineParams) (*directvmv1.VirtualMachine, error)

	// GetVirtualMachine retrieves a VM by ID. The error has code
	// connect.CodeNotFound if the VM doesn't exist or its deletion has finished.
	GetVirtualMachine(ctx context.Context, id string) (*directvmv1.VirtualMachine, error)

	// ListVirtualMachines returns one page of the environment's VMs, ordered by ID.
	// If the response has a NextPageToken, there are more. Pass it as PageToken to
	// get them:
	//
	//	params := chalk.ListVirtualMachinesParams{}
	//	for {
	//		res, err := vms.ListVirtualMachines(ctx, params)
	//		if err != nil {
	//			return err
	//		}
	//		for _, vm := range res.VirtualMachines {
	//			fmt.Println(vm.Id)
	//		}
	//		if params.PageToken = res.GetNextPageToken(); params.PageToken == "" {
	//			break
	//		}
	//	}
	ListVirtualMachines(ctx context.Context, params ListVirtualMachinesParams) (*directvmv1.ListVirtualMachinesResponse, error)

	// SetVirtualMachinePorts sets which of a VM's ports are public. Each call
	// replaces both Ports and SSHClosed, so leaving one unset resets it: no Ports
	// closes them all, and SSHClosed false opens SSH. The host applies the change
	// shortly after this returns, all of it or nothing. Poll the VM's PortStatus to
	// see which ports are open and why others are not.
	SetVirtualMachinePorts(ctx context.Context, params SetVirtualMachinePortsParams) (*directvmv1.VirtualMachine, error)

	// StopVirtualMachine starts shutting a VM down, and keeps its disk, addresses
	// and ports. A guest that is still running after 90 seconds loses power. The VM
	// is STOPPING, then STOPPED, and holds its GPUs until it is deleted. The error
	// has code connect.CodeFailedPrecondition if the VM has not launched.
	StopVirtualMachine(ctx context.Context, id string) (*directvmv1.VirtualMachine, error)

	// StartVirtualMachine boots a STOPPED VM from its disk. The VM is STARTING, then
	// RUNNING, which is before it answers SSH. If it cannot start it is STOPPED
	// again, with a message. To restart a VM, wait until it is STOPPED first.
	StartVirtualMachine(ctx context.Context, id string) (*directvmv1.VirtualMachine, error)

	// DeleteVirtualMachine starts destroying a VM and its disk. The VM is DELETING
	// until that finishes. After that, every call for it, including another
	// delete, returns connect.CodeNotFound.
	DeleteVirtualMachine(ctx context.Context, id string) error

	// WaitForVirtualMachine polls until a VM is no longer PROVISIONING, STOPPING or
	// STARTING. It returns an error if the VM is FAILED or the wait times out, along
	// with the last VM it saw. A VM that is STOPPED or DELETING is not an error, so
	// check the status before you connect.
	WaitForVirtualMachine(ctx context.Context, params WaitForVirtualMachineParams) (*directvmv1.VirtualMachine, error)
}

// LaunchVirtualMachineParams configures LaunchVirtualMachine.
type LaunchVirtualMachineParams struct {
	// Spec describes the VM. GpuCount is required: 0, or every GPU on the host. Set
	// either Image or CustomImage.
	Spec *directvmv1.VirtualMachineSpec

	// RequestID makes the launch idempotent: launching again with the same
	// RequestID and Spec returns the first VM. Use a new one for every VM. If
	// empty, one is generated, which covers only this call's own retries.
	RequestID string
}

// ListVirtualMachinesParams configures ListVirtualMachines.
type ListVirtualMachinesParams struct {
	// Limit is the most VMs to return in this page. It defaults to 100, which is
	// also the maximum.
	Limit uint32

	// PageToken is the NextPageToken of the previous page. Leave it empty for the
	// first page. It expires after a few minutes.
	PageToken string
}

// SetVirtualMachinePortsParams configures SetVirtualMachinePorts. Each call
// replaces both Ports and SSHClosed.
type SetVirtualMachinePortsParams struct {
	ID string

	// Ports are all of the VM's public ports, apart from its own SSH port.
	Ports []*directvmv1.Port

	// SSHClosed closes the VM's own SSH port, which is open by default. To move SSH
	// instead, also open another port with GuestPort 22.
	SSHClosed bool
}

// WaitForVirtualMachineParams configures WaitForVirtualMachine.
type WaitForVirtualMachineParams struct {
	ID string

	// Timeout defaults to 20 minutes. A VM with GPUs normally takes several
	// minutes to start, and longer on a host that has just deleted one.
	Timeout time.Duration

	// PollInterval defaults to 5 seconds.
	PollInterval time.Duration
}

// NewVirtualMachineClient creates a VirtualMachineClient. It resolves
// credentials and the environment the same way as NewClient.
//
// Private preview: this API must be enabled for your environment, and it can
// change or be removed in any release.
//
// Example:
//
//	vms, err := chalk.NewVirtualMachineClient(ctx)
//	if err != nil {
//		return err
//	}
//	vm, err := vms.LaunchVirtualMachine(ctx, chalk.LaunchVirtualMachineParams{
//		Spec: &directvmv1.VirtualMachineSpec{
//			NodeId:        nodeID,
//			Hostname:      "trainer",
//			Image:         image,
//			SshPublicKeys: []string{publicKey},
//			GpuCount:      proto.Uint32(8),
//			Vcpus:         64,
//			MemoryGib:     512,
//			DiskGib:       1024,
//		},
//	})
//	if err != nil {
//		return err
//	}
//	vm, err = vms.WaitForVirtualMachine(ctx, chalk.WaitForVirtualMachineParams{ID: vm.Id})
func NewVirtualMachineClient(ctx context.Context, configs ...*ClientConfig) (VirtualMachineClient, error) {
	cfg := &ClientConfig{}
	if len(configs) > 1 {
		return nil, errors.Newf("expected at most one ClientConfig, got %d", len(configs))
	} else if len(configs) == 1 {
		cfg = configs[0]
	}
	return newClientImpl(ctx, cfg)
}

func (c *clientImpl) LaunchVirtualMachine(
	ctx context.Context,
	params LaunchVirtualMachineParams,
) (*directvmv1.VirtualMachine, error) {
	if params.Spec == nil || params.Spec.GpuCount == nil {
		return nil, errors.New("Spec.GpuCount is required, and 0 means no GPUs")
	}
	requestID := params.RequestID
	if requestID == "" {
		requestID = rand.Text()
	}
	res, err := c.virtualMachineClient.LaunchVirtualMachine(ctx, connect.NewRequest(&directvmv1.LaunchVirtualMachineRequest{
		RequestId: requestID,
		Spec:      params.Spec,
	}))
	if err != nil {
		return nil, errors.Wrap(err, "launching virtual machine")
	}
	return res.Msg.GetVirtualMachine(), nil
}

func (c *clientImpl) GetVirtualMachine(ctx context.Context, id string) (*directvmv1.VirtualMachine, error) {
	res, err := c.virtualMachineClient.GetVirtualMachine(ctx, connect.NewRequest(&directvmv1.GetVirtualMachineRequest{
		Id: id,
	}))
	if err != nil {
		return nil, errors.Wrap(err, "getting virtual machine")
	}
	return res.Msg.GetVirtualMachine(), nil
}

func (c *clientImpl) ListVirtualMachines(
	ctx context.Context,
	params ListVirtualMachinesParams,
) (*directvmv1.ListVirtualMachinesResponse, error) {
	res, err := c.virtualMachineClient.ListVirtualMachines(ctx, connect.NewRequest(&directvmv1.ListVirtualMachinesRequest{
		Limit:     ptr.OrNil(params.Limit),
		PageToken: ptr.OrNil(params.PageToken),
	}))
	if err != nil {
		return nil, errors.Wrap(err, "listing virtual machines")
	}
	return res.Msg, nil
}

func (c *clientImpl) SetVirtualMachinePorts(
	ctx context.Context,
	params SetVirtualMachinePortsParams,
) (*directvmv1.VirtualMachine, error) {
	res, err := c.virtualMachineClient.SetVirtualMachinePorts(ctx, connect.NewRequest(&directvmv1.SetVirtualMachinePortsRequest{
		Id:        params.ID,
		Ports:     params.Ports,
		SshClosed: params.SSHClosed,
	}))
	if err != nil {
		return nil, errors.Wrap(err, "setting virtual machine ports")
	}
	return res.Msg.GetVirtualMachine(), nil
}

func (c *clientImpl) StopVirtualMachine(ctx context.Context, id string) (*directvmv1.VirtualMachine, error) {
	res, err := c.virtualMachineClient.StopVirtualMachine(ctx, connect.NewRequest(&directvmv1.StopVirtualMachineRequest{
		Id: id,
	}))
	if err != nil {
		return nil, errors.Wrap(err, "stopping virtual machine")
	}
	return res.Msg.GetVirtualMachine(), nil
}

func (c *clientImpl) StartVirtualMachine(ctx context.Context, id string) (*directvmv1.VirtualMachine, error) {
	res, err := c.virtualMachineClient.StartVirtualMachine(ctx, connect.NewRequest(&directvmv1.StartVirtualMachineRequest{
		Id: id,
	}))
	if err != nil {
		return nil, errors.Wrap(err, "starting virtual machine")
	}
	return res.Msg.GetVirtualMachine(), nil
}

func (c *clientImpl) DeleteVirtualMachine(ctx context.Context, id string) error {
	_, err := c.virtualMachineClient.DeleteVirtualMachine(ctx, connect.NewRequest(&directvmv1.DeleteVirtualMachineRequest{
		Id: id,
	}))
	return errors.Wrap(err, "deleting virtual machine")
}

func (c *clientImpl) WaitForVirtualMachine(
	ctx context.Context,
	params WaitForVirtualMachineParams,
) (*directvmv1.VirtualMachine, error) {
	timeout := params.Timeout
	if timeout <= 0 {
		timeout = defaultVirtualMachineWaitTimeout
	}
	interval := params.PollInterval
	if interval <= 0 {
		interval = defaultVirtualMachinePollInterval
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var last *directvmv1.VirtualMachine
	for {
		vm, err := c.GetVirtualMachine(waitCtx, params.ID)
		if err == nil {
			last = vm
			switch vm.GetStatus() {
			case directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_PROVISIONING,
				directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_STOPPING,
				directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_STARTING:
			case directvmv1.VirtualMachineStatus_VIRTUAL_MACHINE_STATUS_FAILED:
				return vm, errors.Newf("virtual machine %s failed: %s", params.ID, vm.GetMessage())
			default:
				return vm, nil
			}
		} else if waitCtx.Err() == nil {
			return last, err
		}

		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return last, ctx.Err()
			}
			return last, errors.Wrapf(waitCtx.Err(), "virtual machine %s is still %s after %s: %s",
				params.ID, last.GetStatus(), timeout, last.GetMessage())
		case <-time.After(interval):
		}
	}
}
