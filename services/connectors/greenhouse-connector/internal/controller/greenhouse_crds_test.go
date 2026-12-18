/*
Copyright 2026.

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

// Package controller pins the full greenhouse module so its CRD files are
// present in the module cache when envtest loads them during tests.
package controller

import (
	// Blank import keeps github.com/cloudoperators/greenhouse in go.mod so
	// "go mod download" in CI fetches the module and its charts/manager/crds.
	_ "github.com/cloudoperators/greenhouse/pkg/lifecycle"
)
