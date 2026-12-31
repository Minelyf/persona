package voice

import (
	"context"
	"net/url"
)

func (h *hubClient) skydiveBatch(ctx context.Context, machine string, req skydiveBatchRequest) (skydiveBatchResponse, error) {
	var out skydiveBatchResponse
	err := h.call(ctx, "POST", "/api/v1/machines/"+url.PathEscape(machine)+"/skydive/batch", req, &out)
	return out, err
}

func (h *hubClient) skydiveMode(ctx context.Context, req skydiveModeRequest) (skydiveModeResponse, error) {
	var out skydiveModeResponse
	err := h.call(ctx, "POST", "/api/v1/skydive/mode", req, &out)
	return out, err
}

func (h *hubClient) skydiveEmergencyStop(ctx context.Context, machine, reason string) (skydiveModeResponse, error) {
	var out skydiveModeResponse
	err := h.call(ctx, "POST", "/api/v1/skydive/emergency-stop", skydiveEmergencyRequest{Machine: machine, Reason: reason}, &out)
	return out, err
}

func (h *hubClient) skydiveState(ctx context.Context, machine string) (skydiveStateResponse, error) {
	var out skydiveStateResponse
	err := h.call(ctx, "GET", "/api/v1/skydive/state?machine="+url.QueryEscape(machine), nil, &out)
	return out, err
}
