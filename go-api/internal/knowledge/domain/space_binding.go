package domain

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const SpaceBindingBytes = 4096
const SpaceBindingSkew = 60

var ErrSpaceSignature = errors.New("invalid KnowledgeFS binding signature")
var ErrBindingAuthUnavailable = errors.New("tenant binding authorization unavailable")
var ErrSpaceBinding = errors.New("invalid KnowledgeFS tenant binding request")

type SpaceBindingKey struct{ key []byte }

func NewSpaceBindingKey(backend, secret string) *SpaceBindingKey {
	if backend != "tidb_on_qdrant" || len(secret) != 64 {
		return nil
	}
	key, err := hex.DecodeString(secret)
	if err != nil {
		return nil
	}
	return &SpaceBindingKey{key: key}
}

type SpaceBindingRequest struct {
	Tenant, Nonce         string
	Create, AdmissionOnly bool
	Batch                 string
	Count, Dimension      int
}

func lowerHex(s string, n int) bool {
	return len(s) == n && strings.Trim(s, "0123456789abcdef") == ""
}

func (k *SpaceBindingKey) mac(prefix string, data []byte) []byte {
	h := hmac.New(sha256.New, k.key)
	h.Write([]byte(prefix))
	h.Write(data)
	return h.Sum(nil)
}

// Authenticate the original bytes before parsing any client-controlled fields.
// A successful check still requires a cross-process nonce claim.
func (k *SpaceBindingKey) Authenticate(data []byte, sig string, now time.Time) (SpaceBindingRequest, error) {
	var bad SpaceBindingRequest
	if len(data) > SpaceBindingBytes || !hmac.Equal([]byte(hex.EncodeToString(k.mac("kfs-tidb-request-v1\n", data))), []byte(sig)) {
		return bad, ErrSpaceSignature
	}
	raw, ok := spaceJSON(data)
	if !ok {
		return bad, ErrSpaceBinding
	}
	var req SpaceBindingRequest
	req.Tenant, _ = raw["tenant_id"].(string)
	req.Nonce, _ = raw["nonce"].(string)
	req.Create, ok = raw["allow_create"].(bool)
	id, err := uuid.Parse(req.Tenant)
	if !ok || err != nil || id.String() != req.Tenant || !lowerHex(req.Nonce, 32) {
		return bad, ErrSpaceBinding
	}
	stamp, _ := raw["issued_at"].(json.Number)
	issued, err := stamp.Int64()
	if err != nil {
		return bad, ErrSpaceBinding
	}
	for key, v := range raw {
		switch key {
		case "tenant_id", "nonce", "allow_create", "issued_at":
		case "admission_only":
			req.AdmissionOnly, ok = v.(bool)
			if !ok {
				return bad, ErrSpaceBinding
			}
		case "admission":
			if v == nil {
				continue
			}
			batch, _ := v.(Object)
			req.Batch, _ = batch["batch_id"].(string)
			count, _ := batch["point_count"].(json.Number)
			dim, _ := batch["dimension"].(json.Number)
			n, errN := count.Int64()
			d, errD := dim.Int64()
			if !req.Create || len(batch) != 3 || !lowerHex(req.Batch, 64) || errN != nil || n < 1 || n > 64 || errD != nil || d < 1 || d > 16384 {
				return bad, ErrSpaceBinding
			}
			req.Count, req.Dimension = int(n), int(d)
		default:
			return bad, ErrSpaceBinding
		}
	}
	if req.AdmissionOnly && req.Batch == "" {
		return bad, ErrSpaceBinding
	}
	if issued < now.Unix()-SpaceBindingSkew || issued > now.Unix()+SpaceBindingSkew {
		return bad, ErrSpaceSignature
	}
	return req, nil
}

// Never return a plaintext binding through the HTTP interface. Go's
// random-nonce GCM prepends the 12-byte IV expected by the v1 client.
func (k *SpaceBindingKey) Seal(req SpaceBindingRequest, b TiDBBinding, host string, port int) (string, error) {
	response := Object{"tenantId": req.Tenant}
	if req.AdmissionOnly {
		response["admitted"] = true
	} else {
		endpoint, err := tidbGateway(b.Endpoint)
		if err != nil || b.ClusterID == "" || b.Account == "" || b.Password == "" {
			return "", ErrVectorRoute
		}
		response["clusterId"], response["qdrantUrl"] = b.ClusterID, endpoint
		response["account"], response["password"] = b.Account, b.Password
		response["sqlHost"], response["sqlPort"] = host, port
	}
	clear, err := json.Marshal(response)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(k.mac("kfs-tidb-response-key-v1", nil))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return "", err
	}
	aad := []byte("kfs-tidb-response-v1\n" + req.Tenant + "\n" + req.Nonce)
	return base64.StdEncoding.EncodeToString(gcm.Seal(nil, nil, clear, aad)), nil
}

func tidbGateway(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.EscapedPath() != "" && u.EscapedPath() != "/" || strings.Contains(endpoint, "\\") || strings.IndexFunc(endpoint, unicode.IsSpace) >= 0 {
		return "", ErrVectorRoute
	}
	port := 6333
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return "", ErrVectorRoute
		}
	}
	return "https://" + net.JoinHostPort(strings.ToLower(u.Hostname()), strconv.Itoa(port)), nil
}
