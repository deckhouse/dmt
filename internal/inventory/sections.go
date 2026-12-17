/*
Copyright 2026 Flant JSC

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

package inventory

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/iancoleman/strcase"

	"github.com/deckhouse/dmt/internal/modules/render"
)

func list(v any) []any    { a, _ := v.([]any); return a }
func object(v any) fields { m, _ := v.(fields); return m }

func pick(m fields, keys ...string) fields {
	out := fields{}

	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}

	return out
}

// Only inspect known PodSpec locations. Arbitrary CR fields may contain
// unrelated configuration or sensitive data.
func podSpec(kind string, spec fields) fields {
	switch kind {
	case "/Pod":
		return spec
	case "batch/CronJob":
		spec = object(object(spec["jobTemplate"])["spec"])
	case "apps/Deployment", "apps/DaemonSet", "apps/StatefulSet", "apps/ReplicaSet", "batch/Job", "/ReplicationController":
	default:
		return nil
	}

	return object(object(spec["template"])["spec"])
}

func collectPersistentVolumes(kind string, spec, pod fields, emit func(string, fields)) {
	switch kind {
	case "/PersistentVolume", "/PersistentVolumeClaim":
		emit("persistentVolumes", fields{"spec": spec})
	case "apps/StatefulSet":
		for _, item := range list(spec["volumeClaimTemplates"]) {
			template := object(item)
			emit("persistentVolumes", fields{
				"volumeName":          object(template["metadata"])["name"],
				"volumeClaimTemplate": pick(template, "spec"),
			})
		}
	}

	for _, item := range list(pod["volumes"]) {
		volume := object(item)
		if claim := object(volume["persistentVolumeClaim"]); claim != nil {
			emit("persistentVolumes", fields{
				"volumeName":            volume["name"],
				"persistentVolumeClaim": pick(claim, "claimName", "readOnly"),
			})
		}

		if template := object(object(volume["ephemeral"])["volumeClaimTemplate"]); template != nil {
			emit("persistentVolumes", fields{
				"volumeName":          volume["name"],
				"volumeClaimTemplate": pick(template, "spec"),
				"ephemeral":           true,
			})
		}
	}
}

func collectAlerts(group fields, emit func(string, fields)) {
	for _, item := range list(group["rules"]) {
		rule := object(item)
		if name, _ := rule["alert"].(string); name == "" {
			continue
		}

		row := pick(rule, "alert", "expr", "for", "labels")
		if name, ok := group["name"]; ok {
			row["group"] = name
		}

		labels := object(rule["labels"])
		if level, ok := labels["severity_level"]; ok {
			severity := fmt.Sprint(level)
			if _, err := strconv.Atoi(severity); err != nil {
				severity = "undefined"
			}

			row["severity"] = severity
		} else if severity, ok := labels["severity"]; ok {
			row["severity"] = severity
		}

		annotations := object(rule["annotations"])
		for k, v := range pick(annotations, "summary", "description") {
			row[k] = v
		}

		if text, _ := annotations["d8_doc_description"].(string); text != "" {
			row["description"] = text
		}

		format, ok := annotations["plk_markup_format"].(string)
		if !ok {
			format = "default"
		}

		row["markupFormat"] = format
		emit("alerts", row)
	}
}

func role(o render.Object, ref fields, seen map[string]bool) fields {
	row := pick(o.Object, "rules", "subjects", "roleRef", "aggregationRule")
	if roleRef := object(row["roleRef"]); roleRef != nil {
		group, _ := roleRef["apiGroup"].(string)
		name, _ := roleRef["name"].(string)
		kind, _ := roleRef["kind"].(string)

		ns := ref["namespace"]
		if kind == "ClusterRole" {
			ns = ""
		}

		row["roleRendered"] = seen[objectKey(group, kind, ns, name)]
	}

	if o.GetKind() == "ClusterRole" {
		if level := o.GetAnnotations()["user-authz.deckhouse.io/access-level"]; level != "" {
			row["accessLevel"] = level
		} else if level, ok := strings.CutPrefix(o.GetName(), "user-authz:"); ok {
			row["accessLevel"] = strcase.ToCamel(level)
		}

		labels := map[string]string{}

		for k, v := range o.GetLabels() {
			if strings.HasPrefix(k, "rbac.deckhouse.io/") {
				labels[k] = v
			}
		}

		if len(labels) > 0 {
			row["rbacV2"] = labels
		}
	}

	return row
}
