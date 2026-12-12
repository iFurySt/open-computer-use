package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"testing"
)

func tinyPNG(t *testing.T) string {
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buffer.Bytes())
}

func TestScreenshotAndZoomUseTheCapturedArea(t *testing.T) {
	svc := newService()
	encoded := tinyPNG(t)
	var requests []psRequest
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		requests = append(requests, request)
		response := &psResponse{OK: true, Text: request.Tool, Image: encoded}
		if request.Tool == "screenshot" {
			response.Capture = &captureInfo{X: -100, Y: 0, Width: 1000, Height: 500, Scale: 0.5}
		}
		return response, nil
	}
	if result := svc.callTool("zoom", map[string]any{"x": 1.0, "y": 1.0, "width": 5.0, "height": 5.0}); !result.IsError {
		t.Fatal("zoom without a screenshot was accepted")
	}
	result := svc.callTool("screenshot", map[string]any{"monitor": 2.0})
	if result.IsError || len(result.Content) != 2 || result.Content[1].Type != "image" || requests[0].Monitor != 2 {
		t.Fatalf("screenshot: %#v %+v", result, requests)
	}
	if result := svc.callTool("zoom", map[string]any{"x": 100.0, "y": 50.0, "width": 40.0, "height": 20.0}); result.IsError {
		t.Fatalf("zoom: %#v", result)
	}
	area := requests[1].Area
	if requests[1].Tool != "zoom" || area == nil || area.X != 100 || area.Y != 100 || area.Width != 80 || area.Height != 40 {
		t.Fatalf("zoom area in screen pixels: %+v", area)
	}
	if result := svc.callTool("zoom", map[string]any{"x": 600.0, "y": 0.0, "width": 10.0, "height": 10.0}); !result.IsError {
		t.Fatal("a zoom outside the screenshot was accepted")
	}
	for _, monitor := range []any{-1.0, 1.5, "two"} {
		if result := svc.callTool("screenshot", map[string]any{"monitor": monitor}); !result.IsError {
			t.Fatalf("monitor %#v was accepted", monitor)
		}
	}
}

func TestScreenCaptureCanBeTurnedOff(t *testing.T) {
	t.Setenv("OPEN_COMPUTER_USE_DISABLE_SCREEN_CAPTURE", "1")
	svc := newService()
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		t.Fatalf("the runtime was called: %+v", request)
		return nil, nil
	}
	if result := svc.callTool("screenshot", map[string]any{}); !result.IsError {
		t.Fatal("screenshot ran while turned off")
	}
}
