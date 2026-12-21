package main

import (
	"context"
	"errors"
	"net/http"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
)

type connectionCloser struct{ core *coreclient.Client }

func (m connectionCloser) Run(ctx context.Context, _ string, r c.Request) (any, error) {
	closed, err := m.core.CloseConnection(ctx, r.ID)
	if err != nil {
		var status *coreclient.HTTPError
		if errors.As(err, &status) && status.StatusCode == http.StatusConflict {
			return nil, c.ErrConflict
		}
		return nil, err
	}
	return c.Closed{Closed: closed}, nil
}
