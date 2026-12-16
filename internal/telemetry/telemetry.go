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

// Package telemetry sets up OpenTelemetry tracing for the gate and the runner from the standard
// OTEL_* environment variables. Without an endpoint nothing is exported; trace context still passes.
package telemetry

import (
	"context"
	"os"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// TracesURL is where OTLP/HTTP traces go according to the environment, or "" when nothing is exported.
func TracesURL() string {
	if u := os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"); u != "" {
		return u
	}
	if u := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); u != "" {
		return strings.TrimSuffix(u, "/") + "/v1/traces"
	}
	return ""
}

// AgentAttributes identify an agent's gate or runner in its telemetry resource.
func AgentAttributes(namespace, name string) []attribute.KeyValue {
	return []attribute.KeyValue{attribute.String("k8s.namespace.name", namespace), attribute.String("crewkube.agent", name)}
}

// Setup installs W3C trace context propagation and, when TracesURL is set, an OTLP/HTTP exporter;
// sampling follows OTEL_TRACES_SAMPLER. The returned function flushes and stops the exporter.
func Setup(ctx context.Context, service string, attrs ...attribute.KeyValue) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.TraceContext{})
	if TracesURL() == "" {
		return func(context.Context) error { return nil }, nil
	}
	exporter, err := otlptracehttp.New(ctx) // reads the OTEL_EXPORTER_OTLP_* variables itself
	if err != nil {
		return nil, err
	}
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(
		append(attrs, attribute.String("service.name", service))...))
	if err != nil {
		return nil, err
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(res))
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}
