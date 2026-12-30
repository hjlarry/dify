package domain

import (
	"net/netip"
	"strconv"
	"strings"
)

var ErrNetworkPolicy = Reject(503, "service_unavailable", "Network access policy cannot be evaluated.")

// Evaluate all entries, even after a match. A malformed network anywhere
// in a policy invalidates the result of the current-IP check.
func AllowsClientIP(cidrs []string, clientIP string) (bool, error) {
	client, err := netip.ParseAddr(clientIP)
	if err != nil || client.Zone() != "" || len(cidrs) == 0 {
		return false, ErrNetworkPolicy
	}
	client = client.Unmap()
	allowed := false
	for _, raw := range cidrs {
		host, suffix, explicit := strings.Cut(raw, "/")
		addr, err := netip.ParseAddr(host)
		if err != nil || addr.Zone() != "" {
			return false, ErrNetworkPolicy
		}
		bits := addr.BitLen()
		if explicit {
			n, err := strconv.ParseUint(suffix, 10, 8)
			if err != nil || int(n) > bits {
				return false, ErrNetworkPolicy
			}
			bits = int(n)
		}
		if addr.Is4In6() {
			if bits < 96 {
				return false, ErrNetworkPolicy
			}
			addr = addr.Unmap()
			bits -= 96
		}
		if netip.PrefixFrom(addr, bits).Contains(client) {
			allowed = true
		}
	}
	return allowed, nil
}

type NetworkApp struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Mode           string  `json:"mode"`
	Icon           *string `json:"icon"`
	IconType       *string `json:"icon_type"`
	IconBackground *string `json:"icon_background"`
	BoundAgent     *string `json:"bound_agent_id"`
}

func (a NetworkApp) AvailablePoints() ([]string, error) {
	switch a.Mode {
	case "workflow":
		return []string{"webapp", "service_api", "mcp", "trigger"}, nil
	case "chat", "advanced-chat", "agent-chat":
		return []string{"webapp", "service_api", "mcp"}, nil
	case "agent":
		return []string{"webapp", "service_api"}, nil
	default:
		return nil, Reject(400, "network_access_unsupported_app_mode", "Network access control is not supported for app mode '"+a.Mode+"'.")
	}
}
