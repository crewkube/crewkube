/*
Copyright 2026 The CrewKube Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package protocol

import (
	"fmt"
	"strconv"
	"strings"
)

// AmountPattern is the form of a cost amount in the cluster's currency (0001 §6.4): a decimal with at
// most six places, such as 0.25.
const AmountPattern = `^[0-9]{1,12}(\.[0-9]{1,6})?$`

// ParseAmount reads a cost amount as millionths of the currency, so sums stay exact.
func ParseAmount(s string) (int64, error) {
	whole, frac, dot := strings.Cut(s, ".")
	if whole == "" || len(whole) > 12 || dot && frac == "" || len(frac) > 6 || strings.Contains(frac, ".") {
		return 0, fmt.Errorf("amount %q must be a decimal with at most six places", s)
	}
	w, err := strconv.ParseUint(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("amount %q must be a decimal with at most six places", s)
	}
	f := uint64(0)
	if frac != "" {
		if f, err = strconv.ParseUint(frac+strings.Repeat("0", 6-len(frac)), 10, 64); err != nil {
			return 0, fmt.Errorf("amount %q must be a decimal with at most six places", s)
		}
	}
	return int64(w*1_000_000 + f), nil
}

// FormatAmount writes millionths of the currency (not negative) as a decimal without trailing zeros.
func FormatAmount(micros int64) string {
	s := fmt.Sprintf("%d.%06d", micros/1_000_000, micros%1_000_000)
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}
