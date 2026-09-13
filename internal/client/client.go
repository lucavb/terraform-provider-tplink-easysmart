package client

import (
	"context"
	"net/http"
	"time"

	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/model"
	"github.com/lucavb/terraform-provider-tplink-easysmart/internal/client/parser"
)

type Config struct {
	BaseURL    string
	Username   string
	Password   string
	Timeout    time.Duration
	HTTPClient *http.Client
}

type Client interface {
	// GetConfigBackup downloads and decodes the binary config backup
	// (GET /config_back.cgi). Read paths rebind to this verified snapshot
	// for empirically confirmed fields; download and decode failures are
	// returned so callers surface them instead of falling back.
	GetConfigBackup(context.Context) (parser.Config, error)
	Authenticate(context.Context) error
	GetSystemInfo(context.Context) (model.SystemInfo, error)
	GetPorts(context.Context) ([]model.Port, error)
	GetManagementIP(context.Context) (model.ManagementIP, error)
	GetVLANs(context.Context) (model.VLANTable, error)
	GetPVIDs(context.Context) ([]model.PortPVID, error)
	GetIGMPSnooping(context.Context) (model.IGMPSnooping, error)
	GetLAGs(context.Context) (model.LAGInfo, error)
	GetQoSMode(context.Context) (model.QoSMode, error)
	GetPortQoSPriorities(context.Context) ([]model.PortQoSPriority, error)
	GetPortBandwidthControls(context.Context) ([]model.PortBandwidthControl, error)
	GetPortStormControls(context.Context) ([]model.PortStormControl, error)
	UpsertVLAN(context.Context, int, string, []int, []int) error
	DeleteVLAN(context.Context, int) error
	SetPortPVID(context.Context, int, int) error
	UpdatePortSettings(context.Context, int, *bool, *int, *int) error
	UpdateIGMPSnooping(context.Context, bool, bool) error
	UpsertLAG(context.Context, int, []int) error
	DeleteLAG(context.Context, int) error
	UpdateQoSMode(context.Context, int) error
	SetPortQoSPriority(context.Context, int, int) error
	SetPortBandwidthControl(context.Context, int, int, int) error
	SetPortStormControl(context.Context, int, bool, int, []int) error
}
