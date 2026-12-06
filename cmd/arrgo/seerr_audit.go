package main

import (
	"context"
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/seerr"
)

type seerrAuditClient struct {
	client *seerr.ManagedClient
	logs   *logger.Service
}

func (c seerrAuditClient) BeginOperation(ctx context.Context) (context.Context, error) {
	ctx, err := c.client.BeginOperation(ctx)
	c.log("Starting request reconciliation", err)
	return ctx, err
}

func (c seerrAuditClient) ListRequests(ctx context.Context, server fulfillment.ExternalServer) ([]fulfillment.ExternalRequest, error) {
	requests, err := c.client.ListRequests(ctx, server)
	c.log(fmt.Sprintf("Read %d Seerr requests", len(requests)), err)
	return requests, err
}

func (c seerrAuditClient) UpdateMediaStatus(ctx context.Context, server fulfillment.ExternalServer, mediaID, status string, is4k bool) error {
	err := c.client.UpdateMediaStatus(ctx, server, mediaID, status, is4k)
	c.log(fmt.Sprintf("Set Seerr media %s to %s", mediaID, status), err)
	return err
}

func (c seerrAuditClient) log(message string, err error) {
	if c.logs == nil {
		return
	}
	if err != nil {
		c.logs.Error("Seerr", message, err)
		return
	}
	c.logs.Info("Seerr", message)
}
