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
package web

import (
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/penny-vault/pvdata/library"
	"github.com/spf13/viper"
)

func CreateFiberApp(myLibrary *library.Library, registry *RunRegistry, logCapture *LogCapture, scheduler *Scheduler) *fiber.App {
	app := fiber.New()

	// Inject shared library connection pool, run registry, log-capture
	// sink, and scheduler into request context.
	app.Use(func(c fiber.Ctx) error {
		c.Locals("library", myLibrary)
		c.Locals("registry", registry)
		c.Locals("logCapture", logCapture)
		c.Locals("scheduler", scheduler)

		return c.Next()
	})

	// CORS configuration
	corsOrigins := viper.GetString("web.cors_origins")
	if corsOrigins == "" {
		corsOrigins = "http://localhost:5173, http://localhost:9000"
	}

	origins := strings.Split(corsOrigins, ",")
	for i := range origins {
		origins[i] = strings.TrimSpace(origins[i])
	}

	app.Use(cors.New(cors.Config{
		AllowOrigins: origins,
		AllowHeaders: []string{"Origin", "Content-Type", "Accept", "Authorization"},
	}))

	// Or extend your config for customization
	// Logging remote IP and Port
	app.Use(logger.New(logger.Config{
		Format: "[${ip}]:${port} ${status} - ${method} ${path}\n",
	}))

	SetupRoutes(app)
	SetupSPA(app)

	return app
}
