package mcms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Config holds persisted MCMS V5 integration settings.
type Config struct {
	Enabled             bool   `json:"enabled"`
	BaseURL             string `json:"baseUrl"`
	AccessKey           string `json:"accessKey"`
	SecretKey           string `json:"secretKey"`
	SyncIntervalMinutes int    `json:"syncIntervalMinutes"`
	PushBackHardware    bool   `json:"pushBackHardware"`
	AutoBindAssetCode   bool   `json:"autoBindAssetCode"`
}

// PhoneDTO mirrors MCMS V5's Phone entity exposed at /api/open/phone.
type PhoneDTO struct {
	ID                    int    `json:"id"`
	Code                  string `json:"code"`
	Name                  string `json:"name"`
	Brand                 string `json:"brand"`
	Model                 string `json:"model"`
	Color                 string `json:"color"`
	Storage               string `json:"storage"`
	IMEI                  string `json:"imei"`
	IMEI2                 string `json:"imei2"`
	SerialNumber          string `json:"serialNumber"`
	SimSlotCount          int    `json:"simSlotCount"`
	DeviceStatus          string `json:"deviceStatus"`
	CustodianEmployeeID   int    `json:"custodianEmployeeId"`
	CustodianEmployeeName string `json:"custodianEmployeeName"`
	Location              string `json:"location"`
	Remark                string `json:"remark"`
}

// Client invokes MCMS V5 OpenAPI endpoints using X-Access-Key / X-Secret-Key headers.
type Client struct {
	cfg        Config
	httpClient *http.Client
}

func NewClient(cfg Config) *Client {
	return &Client{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
}

func (c *Client) doRequest(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	base := strings.TrimRight(strings.TrimSpace(c.cfg.BaseURL), "/")
	if base == "" {
		return nil, 0, errors.New("MCMS V5 BaseURL 未配置")
	}
	if strings.TrimSpace(c.cfg.AccessKey) == "" || strings.TrimSpace(c.cfg.SecretKey) == "" {
		return nil, 0, errors.New("MCMS V5 AccessKey / SecretKey 未配置")
	}

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, base+path, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-Access-Key", c.cfg.AccessKey)
	req.Header.Set("X-Secret-Key", c.cfg.SecretKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	return respBytes, resp.StatusCode, err
}

// ListPhones fetches all phone records across pages from MCMS V5 GET /api/open/phone.
func (c *Client) ListPhones(ctx context.Context) ([]PhoneDTO, error) {
	all := make([]PhoneDTO, 0)
	pageSize := 200
	for page := 1; page <= 50; page++ {
		raw, status, err := c.doRequest(ctx, http.MethodGet, fmt.Sprintf("/api/open/phone?page=%d&pageSize=%d", page, pageSize), nil)
		if err != nil {
			return nil, err
		}
		if status < 200 || status >= 300 {
			return nil, fmt.Errorf("MCMS /api/open/phone returned HTTP %d: %s", status, strings.TrimSpace(string(raw)))
		}

		// Compatible with MCMS PagedResponse { data: [...], total: N } or { code: 0, data: { items/list/data: [...] } }
		var envelope struct {
			Code    int             `json:"code"`
			Message string          `json:"message"`
			Total   int             `json:"total"`
			Data    json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, fmt.Errorf("parse MCMS response: %w", err)
		}

		var pageItems []PhoneDTO
		if err := json.Unmarshal(envelope.Data, &pageItems); err != nil {
			var nested struct {
				Items []PhoneDTO `json:"items"`
				List  []PhoneDTO `json:"list"`
				Data  []PhoneDTO `json:"data"`
				Total int        `json:"total"`
			}
			if err2 := json.Unmarshal(envelope.Data, &nested); err2 == nil {
				if len(nested.Items) > 0 {
					pageItems = nested.Items
				} else if len(nested.List) > 0 {
					pageItems = nested.List
				} else {
					pageItems = nested.Data
				}
				if envelope.Total == 0 {
					envelope.Total = nested.Total
				}
			}
		}

		all = append(all, pageItems...)
		if len(pageItems) < pageSize || (envelope.Total > 0 && len(all) >= envelope.Total) {
			break
		}
	}
	return all, nil
}

// UpdatePhoneHardware pushes missing hardware fields back to MCMS V5 PUT /api/open/phone/{id}.
func (c *Client) UpdatePhoneHardware(ctx context.Context, phoneID int, patch map[string]any) error {
	raw, status, err := c.doRequest(ctx, http.MethodPut, fmt.Sprintf("/api/open/phone/%d", phoneID), patch)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("MCMS PUT /api/open/phone/%d returned HTTP %d: %s", phoneID, status, strings.TrimSpace(string(raw)))
	}
	return nil
}

// TestConnection verifies credentials against GET /api/open/phone?page=1&pageSize=1.
func (c *Client) TestConnection(ctx context.Context) (int, error) {
	raw, status, err := c.doRequest(ctx, http.MethodGet, "/api/open/phone?page=1&pageSize=1", nil)
	if err != nil {
		return 0, err
	}
	if status < 200 || status >= 300 {
		return 0, fmt.Errorf("HTTP %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var env struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(raw, &env)
	return env.Total, nil
}
