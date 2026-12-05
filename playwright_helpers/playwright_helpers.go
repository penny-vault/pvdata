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
package playwright_helpers

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"github.com/mxschmitt/playwright-go"
	"github.com/rs/zerolog"
	"github.com/spf13/viper"
)

// stealth.min.js is injected into pages to evade bot detection.
// To update: npx extract-stealth-evasions@latest
// then copy stealth.min.js into this directory.
//
//go:embed stealth.min.js
var stealthJS string

// StealthPage creates a new playwright page with stealth js loaded to prevent bot detection
func StealthPage(browserContext playwright.BrowserContext) (playwright.Page, error) {
	page, err := browserContext.NewPage()
	if err != nil {
		return nil, fmt.Errorf("could not create page: %w", err)
	}

	if err = page.AddInitScript(playwright.Script{
		Content: playwright.String(stealthJS),
	}); err != nil {
		return nil, fmt.Errorf("could not load stealth mode: %w", err)
	}

	return page, nil
}

// BuildUserAgent dynamically determines the user agent and removes the headless identifier
func BuildUserAgent(browser playwright.Browser) (string, error) {
	browserContext, err := browser.NewContext()
	if err != nil {
		return "", fmt.Errorf("could not create context for building user agent: %w", err)
	}
	defer browserContext.Close()

	page, err := browserContext.NewPage()
	if err != nil {
		return "", fmt.Errorf("could not create page for building user agent: %w", err)
	}

	resp, err := page.Goto("https://playwright.dev", playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateNetworkidle,
	})
	if err != nil {
		return "", fmt.Errorf("could not load https://playwright.dev: %w", err)
	}

	if resp == nil {
		return "", errors.New("no response from https://playwright.dev")
	}

	headers, err := resp.Request().AllHeaders()
	if err != nil {
		return "", fmt.Errorf("could not load request headers: %w", err)
	}

	return strings.ReplaceAll(headers["user-agent"], "Headless", ""), nil
}

// StartPlaywright starts the playwright server and browser, it then creates a new context and page with the stealth extensions loaded.
// On error everything it started is shut down again.
func StartPlaywright(ctx context.Context, headless bool) (page playwright.Page, browserContext playwright.BrowserContext, browser playwright.Browser, pw *playwright.Playwright, err error) {
	logger := zerolog.Ctx(ctx)

	defer func() {
		if err != nil {
			StopPlaywright(ctx, nil, nil, browser, pw)

			page, browserContext, browser, pw = nil, nil, nil, nil
		}
	}()

	if pw, err = playwright.Run(); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("could not launch playwright: %w", err)
	}

	if browser, err = pw.Chromium.Launch(playwright.BrowserTypeLaunchOptions{
		Headless: playwright.Bool(headless),
	}); err != nil {
		return nil, nil, nil, pw, fmt.Errorf("could not launch Chromium: %w", err)
	}

	logger.Info().Bool("Headless", headless).Str("ExecutablePath", pw.Chromium.ExecutablePath()).Str("BrowserVersion", browser.Version()).Msg("starting playwright")

	// calculate user-agent
	userAgent := viper.GetString("user_agent")
	if userAgent == "" {
		if userAgent, err = BuildUserAgent(browser); err != nil {
			return nil, nil, browser, pw, err
		}
	}

	logger.Info().Str("UserAgent", userAgent).Msg("using user-agent")

	// create context
	if browserContext, err = browser.NewContext(playwright.BrowserNewContextOptions{
		UserAgent: playwright.String(userAgent),
	}); err != nil {
		return nil, nil, browser, pw, fmt.Errorf("could not create browser context: %w", err)
	}

	if page, err = StealthPage(browserContext); err != nil {
		return nil, nil, browser, pw, err
	}

	if err = BlockTrackers(ctx, page); err != nil {
		return nil, nil, browser, pw, err
	}

	return page, browserContext, browser, pw, nil
}

// BlockTrackers aborts requests to ad and tracker domains.
func BlockTrackers(ctx context.Context, page playwright.Page) error {
	logger := zerolog.Ctx(ctx)

	// block a variety of domains that contain trackers and ads
	err := page.Route("**/*", func(route playwright.Route) {
		request := route.Request()
		if strings.Contains(request.URL(), "google.com") ||
			strings.Contains(request.URL(), "googletagservices.com") ||
			strings.Contains(request.URL(), "googlesyndication.com") ||
			strings.Contains(request.URL(), "facebook.com") ||
			strings.Contains(request.URL(), "moatpixel.com") ||
			strings.Contains(request.URL(), "moatads.com") ||
			strings.Contains(request.URL(), "adsystem.com") ||
			strings.Contains(request.URL(), "connatix.com") ||
			strings.Contains(request.URL(), "prebid") ||
			strings.Contains(request.URL(), "sodar") ||
			strings.Contains(request.URL(), "auction") ||
			strings.Contains(request.URL(), "rubiconproject.com") ||
			strings.Contains(request.URL(), "pubmatic.com") ||
			strings.Contains(request.URL(), "amazon-adsystem.com") ||
			strings.Contains(request.URL(), "adnxs.com") ||
			strings.Contains(request.URL(), "lijit.com") ||
			strings.Contains(request.URL(), "3lift.com") ||
			strings.Contains(request.URL(), "doubleclick.net") ||
			strings.Contains(request.URL(), "bidswitch.net") ||
			strings.Contains(request.URL(), "casalemedia.com") ||
			strings.Contains(request.URL(), "yahoo.com") ||
			strings.Contains(request.URL(), "sitescout.com") ||
			strings.Contains(request.URL(), "ipredictive.com") ||
			strings.Contains(request.URL(), "uat5-b.investingchannel.com") ||
			strings.Contains(request.URL(), "eyeota.net") {
			err := route.Abort("failed")
			if err != nil {
				logger.Error().Err(err).Msg("failed blocking route")
			}

			return
		}

		/*
			if request.ResourceType() == "image" {
				err := route.Abort("failed")
				if err != nil {
					logger.Error().Err(err).Msg("failed blocking image")
				}
			}
		*/

		if err := route.Continue(); err != nil {
			logger.Error().Err(err).Msg("failed continueing route")
		}
	})
	if err != nil {
		return fmt.Errorf("could not set up tracker blocking: %w", err)
	}

	return nil
}

// StopPlaywright closes the browser and stops playwright, skipping anything that was never started.
func StopPlaywright(ctx context.Context, page playwright.Page, browserContext playwright.BrowserContext, browser playwright.Browser, pw *playwright.Playwright) {
	logger := zerolog.Ctx(ctx)

	if browser != nil {
		logger.Info().Msg("closing browser")

		if err := browser.Close(); err != nil {
			logger.Error().Err(err).Msg("error encountered when closing browser")
		}
	}

	if pw != nil {
		logger.Info().Msg("stopping playwright")

		if err := pw.Stop(); err != nil {
			logger.Error().Err(err).Msg("error encountered when stopping playwright")
		}
	}
}
