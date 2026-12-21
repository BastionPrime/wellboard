package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/wellboard/wellboard/internal/model"
)

const connectionClosePath = "v0/connection-close"

var errConnectionCloseResponse = errors.New("invalid core connection-close response")

func validConnectionID(id string) bool {
	if len(id) != 36 || id[14] != '4' || !(id[19] == '8' || id[19] == '9' || id[19] == 'a' || id[19] == 'b') {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		switch i {
		case 8, 13, 18, 23:
			if ch != '-' {
				return false
			}
		default:
			if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f') {
				return false
			}
		}
	}
	return true
}

func (c *Client) CloseConnection(ctx context.Context, id string) (bool, error) {
	if !validConnectionID(id) {
		return false, model.ErrProfile
	}
	body := []byte(`{"id":"` + id + `"}`)
	var raw json.RawMessage
	if err := c.request(ctx, http.MethodPost, connectionClosePath, body, &raw); err != nil {
		return false, err
	}
	var response struct {
		ID     string `json:"id"`
		Closed *bool  `json:"closed"`
	}
	if !model.StrictJSON(raw, &response) || response.ID != id || response.Closed == nil {
		return false, errConnectionCloseResponse
	}
	return *response.Closed, nil
}
