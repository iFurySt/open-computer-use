package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"math"
	"strings"
)

// captureInfo is where the last full-screen screenshot came from: its screen area and the factor by which the
// image was scaled, so zoom can turn image coordinates back into screen pixels.
type captureInfo struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Scale  float64 `json:"scale"`
}

func screenCaptureDisabled() bool {
	return envFlagEnabled("OPEN_COMPUTER_USE_DISABLE_SCREEN_CAPTURE")
}

func imageResult(text, encoded string) (toolCallResult, error) {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return toolCallResult{}, errors.New("the screen capture was not valid base64")
	}
	if _, err := png.DecodeConfig(bytes.NewReader(data)); err != nil {
		return toolCallResult{}, errors.New("the screen capture was not a valid PNG")
	}
	return toolCallResult{Content: []contentItem{
		{Type: "text", Text: text},
		{Type: "image", Data: strings.TrimSpace(encoded), MimeType: "image/png"},
	}}, nil
}

func optionalMonitor(args map[string]any) (int, error) {
	value := optionalFloat(args, "monitor")
	if value == nil {
		if _, present := args["monitor"]; present {
			return 0, errors.New("monitor must be a whole number: 0 for all monitors, or 1, 2, ... for one")
		}
		return 0, nil
	}
	if *value < 0 || *value != math.Trunc(*value) || *value > 64 {
		return 0, errors.New("monitor must be a whole number: 0 for all monitors, or 1, 2, ... for one")
	}
	return int(*value), nil
}

func (s *service) screenshot(monitor int) toolCallResult {
	if screenCaptureDisabled() {
		return textResult("Screen capture is turned off by OPEN_COMPUTER_USE_DISABLE_SCREEN_CAPTURE.", true)
	}
	response, err := s.runBridge(psRequest{Tool: "screenshot", Monitor: monitor})
	if err != nil {
		return textResult(err.Error(), true)
	}
	if !response.OK {
		return textResult(response.Error, true)
	}
	if response.Capture == nil || response.Capture.Scale <= 0 {
		return textResult("Windows runtime did not describe the screen capture.", true)
	}
	result, err := imageResult(response.Text, response.Image)
	if err != nil {
		return textResult(err.Error(), true)
	}
	capture := *response.Capture
	s.lastCapture = &capture
	return result
}

func (s *service) zoom(x, y, width, height *float64) toolCallResult {
	if screenCaptureDisabled() {
		return textResult("Screen capture is turned off by OPEN_COMPUTER_USE_DISABLE_SCREEN_CAPTURE.", true)
	}
	if x == nil || y == nil || width == nil || height == nil {
		return textResult("zoom requires x, y, width and height in the last screenshot's pixels", true)
	}
	if *width <= 0 || *height <= 0 {
		return textResult("zoom width and height must be greater than 0", true)
	}
	capture := s.lastCapture
	if capture == nil {
		return textResult("No screenshot to zoom into. Run screenshot first; zoom takes coordinates in its image.", true)
	}
	area := &frame{
		X:      capture.X + *x/capture.Scale,
		Y:      capture.Y + *y/capture.Scale,
		Width:  *width / capture.Scale,
		Height: *height / capture.Scale,
	}
	if area.X >= capture.X+capture.Width || area.Y >= capture.Y+capture.Height || area.X+area.Width <= capture.X || area.Y+area.Height <= capture.Y {
		return textResult(fmt.Sprintf("That area lies outside the last screenshot, whose image is %.0fx%.0f.", capture.Width*capture.Scale, capture.Height*capture.Scale), true)
	}
	response, err := s.runBridge(psRequest{Tool: "zoom", Area: area})
	if err != nil {
		return textResult(err.Error(), true)
	}
	if !response.OK {
		return textResult(response.Error, true)
	}
	result, err := imageResult(response.Text, response.Image)
	if err != nil {
		return textResult(err.Error(), true)
	}
	return result
}
