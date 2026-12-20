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

package library

import (
	"context"
	"fmt"
)

// AddCUSIPs adds CUSIPs to the assets behind the published assets view, and
// keeps those already stored. figis maps CUSIP to composite FIGI.
func (myLibrary *Library) AddCUSIPs(ctx context.Context, figis map[string]string) error {
	return myLibrary.addIdentifiers(ctx, "cusips", figis)
}

// AddISINs does for ISINs what AddCUSIPs does for CUSIPs.
func (myLibrary *Library) AddISINs(ctx context.Context, figis map[string]string) error {
	return myLibrary.addIdentifiers(ctx, "isins", figis)
}

func (myLibrary *Library) addIdentifiers(ctx context.Context, column string, figis map[string]string) error {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	view, err := LoadPublishedView(ctx, conn, "assets")
	if err != nil {
		return err
	}

	identifiers := make([]string, 0, len(figis))
	composites := make([]string, 0, len(figis))

	for identifier, composite := range figis {
		identifiers = append(identifiers, identifier)
		composites = append(composites, composite)
	}

	for _, source := range view.Sources {
		if _, err := conn.Exec(ctx, fmt.Sprintf(`UPDATE %[1]s AS asset
			SET %[2]s = (SELECT array_agg(DISTINCT identifier ORDER BY identifier)
				FROM unnest(coalesce(asset.%[2]s, '{}') || found.identifiers) AS identifier WHERE identifier <> '')
			FROM (SELECT composite_figi, array_agg(identifier) AS identifiers
				FROM unnest($1::text[], $2::text[]) AS pair(identifier, composite_figi)
				GROUP BY composite_figi) AS found
			WHERE asset.composite_figi = found.composite_figi
				AND NOT coalesce(asset.%[2]s, '{}') @> found.identifiers`, source.TableName, column), identifiers, composites); err != nil {
			return fmt.Errorf("add %s to %s: %w", column, source.TableName, err)
		}
	}

	return nil
}
