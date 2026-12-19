// Copyright 2024
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package edgar holds what providers reading SEC EDGAR share: a rate-limited
// client, the bulk data set file lists and tables, and the fund ticker lists.
package edgar

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/go-resty/resty/v2"
	"golang.org/x/time/rate"
)

// EDGAR locations. Variables so tests can point them at a local server.
var (
	Host            = "https://www.sec.gov"
	FundTickersURL  = "https://www.sec.gov/files/company_tickers_mf.json"
	IssuerTickerURL = "https://www.sec.gov/files/company_tickers.json"
)

// MaxRequestsPerSecond is SEC's fair-access limit.
const MaxRequestsPerSecond = 10

// ErrNotFound means SEC has no document at the URL.
var ErrNotFound = errors.New("not found")

// Client makes rate-limited requests to SEC. It is safe for concurrent use.
type Client struct {
	resty *resty.Client
}

// NewClient returns a client. rateLimit is the configured requests per
// second; anything but a number from 1 to MaxRequestsPerSecond means the
// maximum.
func NewClient(userAgent, rateLimit string) *Client {
	reqPerSec := MaxRequestsPerSecond
	if r, err := strconv.Atoi(rateLimit); err == nil && r > 0 && r < reqPerSec {
		reqPerSec = r
	}

	limiter := rate.NewLimiter(rate.Limit(reqPerSec), 1)

	return &Client{resty: resty.New().
		SetHeader("User-Agent", userAgent).
		SetTimeout(10 * time.Minute).
		SetRetryCount(3).
		SetRetryWaitTime(5 * time.Second).
		AddRetryCondition(func(r *resty.Response, err error) bool {
			return err != nil || (r != nil && (r.StatusCode() == http.StatusTooManyRequests || r.StatusCode() >= 500))
		}).
		OnBeforeRequest(func(_ *resty.Client, r *resty.Request) error {
			return limiter.Wait(r.Context())
		})}
}

// Get returns the document at url, or ErrNotFound.
func (c *Client) Get(ctx context.Context, url string) ([]byte, error) {
	resp, err := c.resty.R().SetContext(ctx).Get(url)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}

	// For a form index that does not exist yet SEC answers 403 with this
	// error. A blocked client gets 403 with an HTML page instead.
	missing := resp.StatusCode() == http.StatusForbidden &&
		bytes.Contains(resp.Body(), []byte("<Code>AccessDenied</Code>"))

	if resp.StatusCode() == http.StatusNotFound || missing {
		return nil, ErrNotFound
	}

	if resp.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d", url, resp.StatusCode())
	}

	return resp.Body(), nil
}

// Download saves url to a temporary file and returns its path. The caller
// removes the file.
func (c *Client) Download(ctx context.Context, url string) (string, error) {
	tmp, err := os.CreateTemp("", "pvdata-sec-*")
	if err != nil {
		return "", err
	}

	path := tmp.Name()
	_ = tmp.Close()

	resp, err := c.resty.R().SetContext(ctx).SetOutput(path).Get(url)
	if err == nil && resp.StatusCode() != http.StatusOK {
		err = fmt.Errorf("status %d", resp.StatusCode())
	}

	if err != nil {
		_ = os.Remove(path)

		return "", fmt.Errorf("download %s: %w", url, err)
	}

	return path, nil
}
