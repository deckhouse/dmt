# Templates Linter

## Overview

The **Templates Linter** validates Helm templates in Deckhouse modules to ensure they follow best practices for high availability, security, monitoring, and resource management. This linter checks pod controllers, services, monitoring configurations, and network resources to maintain consistent quality and operational reliability across all modules.

Proper template validation prevents runtime issues, ensures applications are production-ready with appropriate resource limits and disruption budgets, and maintains consistent monitoring and security practices throughout the platform.

## Rules

| Rule | Description | Configurable | Default |
|------|-------------|--------------|---------|
| [vpa](#vpa) | Validates VerticalPodAutoscalers for pod controllers | ✅ | enabled |
| [vpa-resources-condition](#vpa-resources-condition) | Forbids VPA checks (`has "vertical-pod-autoscaler"`, `autoscaling.k8s.io` capabilities) inside container `resources` | ✅ | enabled (warn) |
| [grantable-definition-name](#grantable-definition-name) | Requires a GrantableClusterResourceDefinition to be named after the plural of its `spec.grantedResource` | ✅ | enabled (warn) |
| [pdb](#pdb) | Validates PodDisruptionBudgets for deployments and statefulsets | ✅ | enabled |
| [kube-rbac-proxy](#kube-rbac-proxy) | Validates kube-rbac-proxy CA certificates in namespaces | ✅ | enabled |
| [service-port](#service-port) | Validates services use named target ports | ✅ | enabled |
| [ingress-rules](#ingress-rules) | Requires snippet annotations to be guarded by an ingress-nginx version check | ✅ | enabled |
| [httproute-rules](#httproute-rules) | Validates that every Ingress has a companion HTTPRoute backed by a ListenerSet | ✅ | enabled |
| [prometheus-rules](#prometheus-rules) | Validates Prometheus rules with promtool and proper templates | ✅ | enabled |
| [alert-grouping-annotations](#alert-grouping-annotations) | Forbids an alert from naming itself as its own `plk_*` group | ✅ | enabled (warn) |
| [grafana-dashboards](#grafana-dashboards) | Validates Grafana dashboard templates | ✅ | enabled |
| [cluster-domain](#cluster-domain) | Validates cluster domain configuration is dynamic | ❌ | enabled |
| [registry](#registry) | Validates registry secret configuration | ❌ | enabled |
| [werf](#werf) | Validates image names in `werf.yaml` do not contain underscores | ❌ | enabled |
| [enabled-modules](#enabled-modules) | Detects usage of `.Values.global.enabledModules` in templates | ✅ | enabled |
| [crd-enabled-modules](#crd-enabled-modules) | Flags deprecated `has "<module>-crd"` checks in `.Values.global.enabledModules` and autofixes them | ✅ | enabled |
| [webhook-configuration-annotations](#webhook-configuration-annotations) | Checks webhook configurations have werf.io/weight or deploy-dependency annotations | ✅ | enabled |
| [mount-points](#mount-points) | Validates that mount-points.yaml directories are used as volumeMounts in pod controllers | ✅ | enabled |
| [openapi-values-quote](#openapi-values-quote) | Requires templates to quote OpenAPI string values that have no `pattern`/`enum`/`format` | ✅ | enabled |
| [schema-validation](#schema-validation) | Strictly decodes every rendered standard Kubernetes resource against its API type | ✅ | enabled |
| [deprecated-httproute-annotations](#deprecated-httproute-annotations) | Flags deprecated annotation keys (e.g. `alb.network.deckhouse.io/response-headers-to-add`) | ✅ | enabled |
| [documentation-links](#documentation-links) | Flags links to the public documentation site (`deckhouse.io`/`deckhouse.ru`) in alerts and dashboards instead of the in-cluster documentation | ✅ | enabled (warn) |
| [ingress-enablement](#ingress-enablement) | Requires Ingress creation to be gated by `helm_lib_module_ingress_enabled` | ✅ | enabled |
| [gateway-enablement](#gateway-enablement) | Requires HTTPRoute/ListenerSet creation to be gated by `helm_lib_module_gateway_enabled` | ✅ | enabled |
| [https-certificate-reuse](#https-certificate-reuse) | Requires a custom certificate to be copied once and reused by Ingress and Gateway API via `helm_lib_module_https_secret_name`'s plain and two-prefix forms | ✅ | enabled |
| [listenerset-redirect](#listenerset-redirect) | Requires every ListenerSet host served over HTTPS to also have an HTTP (port 80) listener for the HTTP→HTTPS redirect | ✅ | enabled |
| [httproute-redirect](#httproute-redirect) | Requires every ListenerSet HTTP (port 80) redirect section to be backed by an HTTPRoute that redirects it to HTTPS | ✅ | enabled |
| [certificate-gateway-issuer](#certificate-gateway-issuer) | Forbids Certificates from pinning `issuerRef.name` to a letsencrypt ClusterIssuer (raw template scan, so conditional Certificates are checked too) | ✅ | enabled |

"Configurable" means that this rule can be configured using the `.dmtlint.yaml` file, including customizing the rule's parameters and/or disabling the rule.

## Rule Details

### vpa

**Purpose:** Ensures all pod controllers (Deployments, DaemonSets, StatefulSets) have corresponding VerticalPodAutoscalers (VPA) configured with proper resource policies. This enables automatic resource optimization and prevents resource exhaustion or waste.

**Description:**

Validates that every pod controller has a VPA targeting it, and that the VPA's container resource policies match the controller's containers. Each container must have proper min/max CPU and memory limits defined to allow VPA to make informed scaling decisions.

**What it checks:**

1. Every Deployment, DaemonSet, and StatefulSet has a corresponding VPA
2. VPA `targetRef` correctly references the controller (kind, name, namespace)
3. VPA `updateMode` must be one of `Off`, `Initial`, `Recreate`, or `InPlaceOrRecreate` (the legacy `Auto` mode is deprecated and reported as an error)
4. VPA has `resourcePolicy.containerPolicies` for all containers (except when `updateMode: "Off"`)
5. Each container policy specifies:
   - `minAllowed.cpu` and `minAllowed.memory`
   - `maxAllowed.cpu` and `maxAllowed.memory`
6. Min values are less than max values
7. Container names match in both directions: every controller container has a VPA policy, and every VPA policy references an existing controller container

**Why it matters:**

VPA ensures pods have appropriate resource requests based on actual usage, preventing:
- Over-provisioning that wastes cluster resources
- Under-provisioning that causes OOM kills and throttling
- Manual intervention for resource tuning

**Examples:**

❌ **Incorrect** - Deployment without VPA:

```yaml
# templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: my-app
  namespace: d8-my-module
spec:
  replicas: 2
  selector:
    matchLabels:
      app: my-app
  template:
    metadata:
      labels:
        app: my-app
    spec:
      containers:
        - name: app
          image: registry.example.com/my-app:v1.0.0
```

**Error:**
```
Error: No VPA is found for object
```

❌ **Incorrect** - VPA missing container policy:

```yaml
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: my-app
  namespace: d8-my-module
spec:
  template:
    spec:
      containers:
        - name: app
          image: registry.example.com/my-app:v1.0.0
        - name: sidecar
          image: registry.example.com/sidecar:v1.0.0
---
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata:
  name: my-app
  namespace: d8-my-module
spec:
  targetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: my-app
  updatePolicy:
    updateMode: Recreate
  resourcePolicy:
    containerPolicies:
      - containerName: app  # ❌ Missing sidecar container
        minAllowed:
          cpu: 10m
          memory: 50Mi
        maxAllowed:
          cpu: 100m
          memory: 200Mi
```

**Error:**
```
Error: The container should have corresponding VPA resourcePolicy entry
Object: Deployment/my-app ; container = sidecar
```

❌ **Incorrect** - VPA with invalid min/max:

```yaml
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata:
  name: my-app
  namespace: d8-my-module
spec:
  targetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: my-app
  updatePolicy:
    updateMode: Recreate
  resourcePolicy:
    containerPolicies:
      - containerName: app
        minAllowed:
          cpu: 200m  # ❌ Min > Max
          memory: 50Mi
        maxAllowed:
          cpu: 100m
          memory: 200Mi
```

**Error:**
```
Error: MinAllowed.cpu for container app should be less than maxAllowed.cpu
```

❌ **Incorrect** - VPA with updateMode Auto:

```yaml
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata:
  name: my-app
  namespace: d8-my-module
spec:
  targetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: my-app
  updatePolicy:
    updateMode: Auto  # ❌ updateMode cannot be "Auto"
  resourcePolicy:
    containerPolicies:
      - containerName: app
        minAllowed:
          cpu: 10m
          memory: 50Mi
        maxAllowed:
          cpu: 100m
          memory: 200Mi
```

**Error:**
```
Error: VPA updateMode cannot be 'Auto' as it is deprecated. Please use 'InPlaceOrRecreate' instead
```

**Why updateMode: Auto is no longer supported:**

The `updateMode: Auto` is no longer supported (considered deprecated) because in the upstream `Vertical Pod Autoscaler`, this mode has been deprecated since `VPA 1.5.1` and is now an alias for `Recreate` - that is, it always works through eviction/recreation of Pods and does not provide the advantages of in-place resizing. 
In `Deckhouse`, this has been fixed with a change: all `Deckhouse-managed VPAs` have been switched from `Auto` to `InPlaceOrRecreate` so that, if Kubernetes support is available, in-place resource updates are performed, and if it is not available, a fallback to eviction is performed. 

**Which mode to use instead of Auto**

Use `InPlaceOrRecreate` — the preferred mode: it attempts to update resources without restarting the Pod and falls back to eviction (`Recreate`) if necessary. 
Use `Recreate` if you only need an eviction-based approach and are consciously prepared for Pod restarts. 
`Off` and `Initial` remain unchanged.

See [PR 17011](https://github.com/deckhouse/deckhouse/pull/17011) for more details.

✅ **Correct** - Deployment with proper VPA:

```yaml
# templates/deployment.yaml
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: my-app
  namespace: d8-my-module
spec:
  replicas: 2
  selector:
    matchLabels:
      app: my-app
  template:
    metadata:
      labels:
        app: my-app
    spec:
      containers:
        - name: app
          image: registry.example.com/my-app:v1.0.0
          resources:
            requests:
              cpu: 50m
              memory: 100Mi
---
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata:
  name: my-app
  namespace: d8-my-module
spec:
  targetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: my-app
  updatePolicy:
    updateMode: Recreate
  resourcePolicy:
    containerPolicies:
      - containerName: app
        minAllowed:
          cpu: 10m
          memory: 50Mi
        maxAllowed:
          cpu: 500m
          memory: 500Mi
```

✅ **Correct** - Multiple containers with VPA:

```yaml
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web-app
  namespace: d8-my-module
spec:
  template:
    spec:
      containers:
        - name: nginx
          image: nginx:latest
        - name: exporter
          image: nginx-exporter:latest
---
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata:
  name: web-app
  namespace: d8-my-module
spec:
  targetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: web-app
  updatePolicy:
    updateMode: Recreate
  resourcePolicy:
    containerPolicies:
      - containerName: nginx
        minAllowed:
          cpu: 10m
          memory: 50Mi
        maxAllowed:
          cpu: 1000m
          memory: 1Gi
      - containerName: exporter
        minAllowed:
          cpu: 10m
          memory: 20Mi
        maxAllowed:
          cpu: 100m
          memory: 100Mi
```

✅ **Correct** - VPA with updateMode Off (no container policies required):

```yaml
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata:
  name: my-app
  namespace: d8-my-module
spec:
  targetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: my-app
  updatePolicy:
    updateMode: "Off"  # ✅ No resourcePolicy required for monitoring-only mode
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      vpa:
        - kind: Deployment
          name: standby-holder  # Exclude specific deployment
        - kind: StatefulSet
          name: temporary-workload
```

---

### pdb

**Purpose:** Ensures Deployments and StatefulSets have PodDisruptionBudgets (PDB) to maintain availability during voluntary disruptions like node drains, upgrades, or cluster maintenance. This prevents service outages during routine operations.

**Description:**

Validates that every Deployment and StatefulSet (excluding DaemonSets) has a corresponding PodDisruptionBudget that matches the pod's labels. The PDB ensures a minimum number of pods remain available during disruptions.

**What it checks:**

1. Every Deployment and StatefulSet has a PDB
2. PDB selector matches pod template labels
3. PDB and controller are in the same namespace
4. PDB has no Helm hook annotations (hooks run before regular resources)

**Why it matters:**

Without PDBs:
- Cluster operations can take down all replicas simultaneously
- Applications become unavailable during maintenance
- Rolling updates may violate availability requirements
- Kubernetes cannot safely evict pods

**Examples:**

❌ **Incorrect** - Deployment without PDB:

```yaml
# templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api-server
  namespace: d8-my-module
spec:
  replicas: 3
  selector:
    matchLabels:
      app: api-server
  template:
    metadata:
      labels:
        app: api-server
    spec:
      containers:
        - name: api
          image: api-server:v1.0.0
```

**Error:**
```
Error: No PodDisruptionBudget found for controller
```

❌ **Incorrect** - PDB with mismatched labels:

```yaml
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api-server
  namespace: d8-my-module
spec:
  replicas: 3
  selector:
    matchLabels:
      app: api-server
  template:
    metadata:
      labels:
        app: api-server
        version: v1
    spec:
      containers:
        - name: api
          image: api-server:v1.0.0
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: api-server-pdb
  namespace: d8-my-module
spec:
  minAvailable: 1
  selector:
    matchLabels:
      app: api-server
      version: v2  # ❌ Version mismatch
```

**Error:**
```
Error: No PodDisruptionBudget matches pod labels of the controller
Value: app=api-server,version=v1
```

❌ **Incorrect** - PDB with Helm hooks:

```yaml
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: api-server-pdb
  namespace: d8-my-module
  annotations:
    helm.sh/hook: pre-install  # ❌ Hooks are not allowed
spec:
  minAvailable: 1
  selector:
    matchLabels:
      app: api-server
```

**Error:**
```
Error: PDB must have no helm hook annotations
```

✅ **Correct** - Deployment with PDB:

```yaml
# templates/deployment.yaml
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api-server
  namespace: d8-my-module
spec:
  replicas: 3
  selector:
    matchLabels:
      app: api-server
  template:
    metadata:
      labels:
        app: api-server
    spec:
      containers:
        - name: api
          image: api-server:v1.0.0
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: api-server-pdb
  namespace: d8-my-module
spec:
  minAvailable: 1
  selector:
    matchLabels:
      app: api-server
```

✅ **Correct** - StatefulSet with maxUnavailable PDB:

```yaml
---
apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: database
  namespace: d8-my-module
spec:
  replicas: 3
  serviceName: database
  selector:
    matchLabels:
      app: database
      component: storage
  template:
    metadata:
      labels:
        app: database
        component: storage
    spec:
      containers:
        - name: postgres
          image: postgres:14
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: database-pdb
  namespace: d8-my-module
spec:
  maxUnavailable: 1  # ✅ Alternative to minAvailable
  selector:
    matchLabels:
      app: database
      component: storage
```

✅ **Correct** - Multiple labels matching:

```yaml
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: frontend
  namespace: d8-my-module
spec:
  replicas: 5
  selector:
    matchLabels:
      app: frontend
      tier: web
      environment: production
  template:
    metadata:
      labels:
        app: frontend
        tier: web
        environment: production
    spec:
      containers:
        - name: nginx
          image: nginx:latest
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: frontend-pdb
  namespace: d8-my-module
spec:
  minAvailable: 3
  selector:
    matchLabels:
      app: frontend
      tier: web
      environment: production
```

**Note:** DaemonSets are automatically excluded from PDB validation since they run one pod per node and have different availability semantics.

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      pdb:
        - kind: Deployment
          name: single-replica-app  # Exclude single-replica workloads
        - kind: StatefulSet
          name: test-database
```

---

### kube-rbac-proxy

**Purpose:** Ensures all Deckhouse system namespaces contain the kube-rbac-proxy CA certificate ConfigMap. This certificate is required for secure mTLS communication between components using kube-rbac-proxy for authentication and authorization.

**Description:**

Validates that every namespace starting with `d8-` contains a ConfigMap named `kube-rbac-proxy-ca.crt`. This ConfigMap provides the CA certificate needed for secure communication with kube-rbac-proxy sidecars.

**What it checks:**

1. All namespaces with `d8-` prefix
2. Presence of ConfigMap `kube-rbac-proxy-ca.crt` in each namespace
3. Recommends using `helm_lib_kube_rbac_proxy_ca_certificate` helper

**Why it matters:**

kube-rbac-proxy provides authentication and authorization for Kubernetes components. Without the CA certificate:
- mTLS connections fail
- Metrics endpoints become unavailable
- Security is compromised

**Examples:**

❌ **Incorrect** - Namespace without CA certificate:

```yaml
# templates/namespace.yaml
apiVersion: v1
kind: Namespace
metadata:
  name: d8-my-module
  labels:
    heritage: deckhouse
    module: my-module
```

**Error:**
```
Error: All system namespaces should contain kube-rbac-proxy CA certificate.
       Consider using corresponding helm_lib helper 'helm_lib_kube_rbac_proxy_ca_certificate'.
Object: namespace = d8-my-module
```

✅ **Correct** - Using Helm library helper:

```yaml
# templates/namespace.yaml
---
apiVersion: v1
kind: Namespace
metadata:
  name: d8-my-module
  labels:
    heritage: deckhouse
    module: my-module
---
{{- include "helm_lib_kube_rbac_proxy_ca_certificate" . }}
```

The `helm_lib_kube_rbac_proxy_ca_certificate` helper automatically creates the required ConfigMap:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: kube-rbac-proxy-ca.crt
  namespace: d8-my-module
  labels:
    heritage: deckhouse
    module: my-module
data:
  ca.crt: |
    -----BEGIN CERTIFICATE-----
    ...
    -----END CERTIFICATE-----
```

✅ **Correct** - Manual ConfigMap creation:

```yaml
# templates/configmap.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: kube-rbac-proxy-ca.crt
  namespace: d8-my-module
data:
  ca.crt: {{ .Values.global.discovery.kubeRBACProxyCA | quote }}
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      kube-rbac-proxy:
        - d8-system  # Exclude specific namespace
        - d8-test-namespace
```

---

### service-port

**Purpose:** Ensures Services use named target ports instead of numeric ports. Named ports make configurations more maintainable, self-documenting, and resistant to changes in container port numbers.

**Description:**

Validates that all Service port definitions use named `targetPort` values (strings) rather than numeric values (integers). This improves readability and allows changing container ports without updating Service definitions.

**What it checks:**

1. Every Service port has a `targetPort` field
2. `targetPort` is a named port (string), not a number
3. Named ports should match container port names in pods

**Why it matters:**

Named ports:
- Make Service definitions self-documenting ("https" vs "8443")
- Allow changing container ports without updating Services
- Improve configuration clarity and maintainability
- Reduce errors when multiple ports exist

**Examples:**

❌ **Incorrect** - Numeric target port:

```yaml
# templates/service.yaml
apiVersion: v1
kind: Service
metadata:
  name: web-service
  namespace: d8-my-module
spec:
  selector:
    app: web
  ports:
    - name: http
      port: 80
      targetPort: 8080  # ❌ Numeric port
      protocol: TCP
```

**Error:**
```
Error: Service port must use a named (non-numeric) target port
Object: Service/web-service ; port = http
Value: 8080
```

❌ **Incorrect** - Zero/empty target port:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: api-service
  namespace: d8-my-module
spec:
  selector:
    app: api
  ports:
    - name: https
      port: 443
      targetPort: 0  # ❌ Invalid port
      protocol: TCP
```

**Error:**
```
Error: Service port must use an explicit named (non-numeric) target port
Object: Service/api-service ; port = https
```

✅ **Correct** - Named target port:

```yaml
# templates/service.yaml
apiVersion: v1
kind: Service
metadata:
  name: web-service
  namespace: d8-my-module
spec:
  selector:
    app: web
  ports:
    - name: http
      port: 80
      targetPort: http  # ✅ Named port
      protocol: TCP
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: d8-my-module
spec:
  template:
    spec:
      containers:
        - name: nginx
          ports:
            - name: http  # ✅ Matches Service targetPort
              containerPort: 8080
              protocol: TCP
```

✅ **Correct** - Multiple named ports:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: application
  namespace: d8-my-module
spec:
  selector:
    app: application
  ports:
    - name: http
      port: 80
      targetPort: http  # ✅ Named
      protocol: TCP
    - name: https
      port: 443
      targetPort: https  # ✅ Named
      protocol: TCP
    - name: metrics
      port: 9090
      targetPort: metrics  # ✅ Named
      protocol: TCP
```

✅ **Correct** - Service with pod definition:

```yaml
---
apiVersion: v1
kind: Service
metadata:
  name: database
  namespace: d8-my-module
spec:
  selector:
    app: postgres
  ports:
    - name: postgresql
      port: 5432
      targetPort: postgres  # ✅ Named
---
apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: postgres
  namespace: d8-my-module
spec:
  template:
    spec:
      containers:
        - name: postgres
          image: postgres:14
          ports:
            - name: postgres  # ✅ Container port name matches Service
              containerPort: 5432
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      service-port:
        - name: web-service       # Exclude a specific service port
          port: http
        - name: legacy-service
          port: metrics
```

---

### ingress-rules

**Purpose:** Requires every ingress-nginx snippet annotation to be guarded by
an ingress-nginx annotations version check.

**Description:**

Snippet annotations are discouraged to use in DKP modules. They may be used
only to support legacy ingress-nginx controller versions, or in user namespaces
when the user explicitly allows them at the controller level. The rule reports
an error when an Ingress template uses any
`nginx.ingress.kubernetes.io/*-snippet` annotation without enclosing it in a
Helm conditional that calls
`helm_lib_module_ingress_nginx_annotations_version_ge` with version `1.3.0` or
higher. The helper is available since lib_helm v1.72.30.

The rule does not inspect the snippet directives or suggest replacements for
them. See the [ingress-nginx FAQ](https://deckhouse.io/modules/ingress-nginx/alpha/faq.html#additional-ingress-annotations)
for the supported annotations.

**What it checks:**

1. Every `nginx.ingress.kubernetes.io/*-snippet` annotation in an Ingress
template must be enclosed in a Helm conditional using
`helm_lib_module_ingress_nginx_annotations_version_ge` with a version greater
than or equal to `1.3.0`, for example:

   ```gotemplate
   {{- if include "helm_lib_module_ingress_nginx_annotations_version_ge" (list $ "1.3.0") }}
   ```

   A conditional that uses the helper in a negated form or a snippet placed in
   its `else` branch is accepted as well.
2. An unguarded snippet annotation produces an error that points to the
   replacement documentation.

**Why it matters:**

- Snippet annotations require unsafe ingress-nginx controller options and allow
  arbitrary NGINX directives.
- Users may still enable them explicitly for their own namespaces, but module
  templates must not rely on that.
- The additional validated annotations replace snippets on controllers that
  support them.
- The version check keeps module templates compatible with legacy controllers
  without weakening them on current ones.

**Examples:**

❌ **Unguarded snippet:**

```yaml
# templates/ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  namespace: d8-my-module
  annotations:
    nginx.ingress.kubernetes.io/configuration-snippet: |
      proxy_set_header X-Custom-Header "value";
      # ❌ No version conditional
spec:
  rules:
    - host: dashboard.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: dashboard
                port:
                  name: http
```

This produces an error for the unguarded snippet annotation.

⚠️ **Legacy snippet behind the version switch:**

```yaml
# templates/ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  namespace: d8-my-module
  annotations:
{{- if include "helm_lib_module_ingress_nginx_annotations_version_ge" (list $ "1.3.0") }}
    nginx.ingress.kubernetes.io/configuration-snippet: |
      # Additional custom configuration if needed
      proxy_set_header X-Custom-Header "value";
{{- end }}
spec:
  rules:
    - host: dashboard.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: dashboard
                port:
                  name: http
```

This satisfies the snippet guard. The version can be any value greater than or
equal to `1.3.0`; the snippet may also live in the `else` branch of the same
conditional.

✅ **Ingress without snippet annotations:**

```yaml
# templates/ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: simple-ingress
  namespace: d8-my-module
  annotations:
    nginx.ingress.kubernetes.io/ssl-redirect: "true"
    # ✅ No snippet annotation, so the rule doesn't apply
spec:
  rules:
    - host: app.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: app
                port:
                  name: http
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      # Exclude specific Ingresses by kind and name
      ingress:
        - kind: Ingress
          name: legacy-api
      # Exclude template files and directories from the snippet check
      ingress-paths:
        files:
          - templates/legacy-ingress.yaml
        directories:
          - templates/legacy
```

`ingress` matches rendered objects by `kind`/`name`. `ingress-paths.files`
matches module-relative file paths exactly, and `ingress-paths.directories`
excludes every file under a module-relative directory.

---

### httproute-rules

**Purpose:** Ensures that every module using Ingress-Nginx also ships a Gateway API equivalent — an `HTTPRoute` with a matching `app` label and a `ListenerSet` referenced by that route's `parentRefs`. This is the linter enforcement of DKP's transition to Gateway API.

**Background:**

DKP is moving from Ingress-Nginx toward the Kubernetes Gateway API. The goal is to claim full Gateway API readiness: every module that exposes HTTP traffic must work through both stacks simultaneously during the transition period. When Ingress-Nginx is eventually retired, modules that followed this rule will require no additional changes.

The rule enforces the migration contract:

> *If a module ships an Ingress, it must also ship a functionally equivalent HTTPRoute and a ListenerSet. An Ingress without a Gateway API counterpart is incomplete.*

**What it checks:**

For each `Ingress` object in the module templates:

1. The Ingress has an `app` label.
2. An `HTTPRoute` with the same `app` label value exists in the module templates.
3. The HTTPRoute's `spec.parentRefs` references at least one `ListenerSet` that is also present in the module templates.

**Why it matters:**

- Modules that expose services only through Ingress-Nginx will stop working the moment that controller is removed from a cluster.
- Shipping both resources in parallel keeps the module functional on Ingress-Nginx clusters today and on Gateway-API-only clusters tomorrow — with zero additional effort at migration time.
- The ListenerSet requirement guarantees the HTTPRoute is actually connected to a gateway and not left dangling.

**Examples:**

❌ **Incorrect** — Ingress without a matching HTTPRoute:

```yaml
# templates/ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  namespace: d8-my-module
  labels:
    app: dashboard  # ← app label is present, but no HTTPRoute exists
spec:
  rules:
    - host: dashboard.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: dashboard
                port:
                  number: 80
```

**Error:**
```
Error: Ingress "dashboard" requires a matching HTTPRoute with the same app label, but none was found
```

❌ **Incorrect** — HTTPRoute exists but its `parentRefs` do not reference any `ListenerSet` in the module:

```yaml
# templates/ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  namespace: d8-my-module
  labels:
    app: dashboard
spec:
  rules:
    - host: dashboard.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: dashboard
                port:
                  number: 80
---
# templates/httproute.yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
  namespace: d8-my-module
  labels:
    app: dashboard
spec:
  parentRefs:
    - name: some-external-gateway  # ❌ Not a ListenerSet defined in this module
  rules:
    - matches:
        - path:
            type: PathPrefix
            value: /
      backendRefs:
        - name: dashboard
          port: 80
```

**Error:**
```
Error: HTTPRoute "dashboard" is invalid for Ingress migration:
       spec.parentRefs does not reference any ListenerSet found in module templates
```

❌ **Incorrect** — HTTPRoute has empty `parentRefs`:

```yaml
# templates/httproute.yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
  labels:
    app: dashboard
spec:
  parentRefs: []  # ❌ Empty
  rules:
    - ...
```

**Error:**
```
Error: HTTPRoute "dashboard" is invalid for Ingress migration:
       spec.parentRefs must reference an existing ListenerSet
```

✅ **Correct** — Ingress, HTTPRoute and ListenerSet all present and properly connected:

```yaml
# templates/ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  namespace: d8-my-module
  labels:
    app: dashboard
spec:
  rules:
    - host: dashboard.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: dashboard
                port:
                  number: 80
---
# templates/httproute.yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
  namespace: d8-my-module
  labels:
    app: dashboard  # ✅ Matches Ingress app label
spec:
  parentRefs:
    - name: d8-alb-listener  # ✅ References a ListenerSet defined below
  rules:
    - matches:
        - path:
            type: PathPrefix
            value: /
      backendRefs:
        - name: dashboard
          port: 80
---
# templates/listenerset.yaml
apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: d8-alb-listener  # ✅ Name matches HTTPRoute parentRef
  namespace: d8-my-module
spec:
  parentRef:
    name: default
    namespace: d8-alb
  listeners:
    - name: http
      protocol: HTTP
      port: 80
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      httproute:
        - kind: Ingress
          name: legacy-webhook  # Ingress that cannot yet be migrated
        - kind: Ingress
          name: internal-only
```

---

### prometheus-rules

**Purpose:** Validates Prometheus alerting and recording rules using promtool and ensures proper Helm template structure. This catches syntax errors, invalid queries, and ensures monitoring rules are properly packaged.

**Description:**

Validates PrometheusRule objects and the monitoring template structure. Uses promtool to check rule validity and ensures the module's `monitoring.yaml` template uses the correct Helm library helper for rendering Prometheus rules.

**What it checks:**

1. PrometheusRule objects pass promtool validation
2. PromQL expressions are syntactically correct
3. Rule groups are properly structured
4. Module with `monitoring/prometheus-rules` folder has `templates/monitoring.yaml`
5. `templates/monitoring.yaml` uses `helm_lib_prometheus_rules` helper

**Why it matters:**

Invalid Prometheus rules:
- Fail to load into Prometheus
- Cause alerts to never fire
- Waste resources on broken queries
- Create blind spots in monitoring

**Examples:**

❌ **Incorrect** - Invalid PromQL:

```yaml
# monitoring/prometheus-rules/alerts.yaml
- name: my-module.alerts
  rules:
    - alert: HighErrorRate
      expr: rate(errors_total[5m) > 0.05  # ❌ Missing closing bracket
      for: 5m
      labels:
        severity: warning
      annotations:
        description: Error rate is above 5%
```

**Error:**
```
Error: Promtool check failed for Prometheus rule: unclosed left bracket
```

❌ **Incorrect** - Missing monitoring.yaml template:

```
monitoring/
└── prometheus-rules/
    └── alerts.yaml
templates/
└── deployment.yaml
# ❌ Missing templates/monitoring.yaml
```

**Error:**
```
Error: Module with the 'monitoring' folder should have the 'templates/monitoring.yaml' file
```

❌ **Incorrect** - Wrong template content:

```yaml
# templates/monitoring.yaml
apiVersion: v1
kind: ConfigMap  # ❌ Wrong approach
metadata:
  name: prometheus-rules
data:
  alerts.yaml: |
    # ...
```

**Error:**
```
Error: The content of the 'templates/monitoring.yaml' should be equal to:
{{- include "helm_lib_prometheus_rules" (list . "YOUR NAMESPACE TO DEPLOY RULES: d8-monitoring, d8-system or module namespace") }}
```

✅ **Correct** - Valid PrometheusRule with proper template:

```yaml
# monitoring/prometheus-rules/alerts.yaml
- name: my-module.alerts
  rules:
    - alert: HighErrorRate
      expr: rate(errors_total[5m]) > 0.05
      for: 5m
      labels:
        severity: warning
        module: my-module
      annotations:
        summary: High error rate detected
        description: Error rate is {{ $value | humanizePercentage }} (threshold: 5%)

    - alert: ServiceDown
      expr: up{job="my-module"} == 0
      for: 5m
      labels:
        severity: critical
        module: my-module
      annotations:
        summary: Service is down
        description: "Service {{ $labels.instance }} has been down for more than 5 minutes"
```

```yaml
# templates/monitoring.yaml
{{- include "helm_lib_prometheus_rules" (list . "d8-monitoring") }}
```

✅ **Correct** - Recording rules:

```yaml
# monitoring/prometheus-rules/recording-rules.yaml
- name: my-module.recording
  interval: 30s
  rules:
    - record: my_module:request_duration_seconds:p99
      expr: histogram_quantile(0.99, rate(request_duration_seconds_bucket[5m]))
      labels:
        module: my-module

    - record: my_module:error_rate:5m
      expr: rate(errors_total[5m]) / rate(requests_total[5m])
      labels:
        module: my-module
```

✅ **Correct** - Multiple rule files:

```
monitoring/
└── prometheus-rules/
    ├── alerts.yaml
    ├── recording-rules.yaml
    └── slo-rules.yaml
```

```yaml
# templates/monitoring.yaml
{{- include "helm_lib_prometheus_rules" (list . "d8-system") }}
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    prometheus-rules:
      disable: true  # Disable rule completely
```

---

### alert-grouping-annotations

**Purpose:** Forbids an alerting rule from grouping into a group that carries the alert's own name. The alerts processing system treats such a rule as a circular dependency and refuses to create the event at all, so the alert is never delivered.

**Description:**

Alerts declare their grouping through two annotations whose key suffix ties them together and whose value starts with the name of the group:

- `plk_create_group_if_not_exists__<suffix>` — create the group if it does not exist yet;
- `plk_grouped_by__<suffix>` — put this alert into that group.

The value is a comma-separated list: the first element is the group name (a trigger name), the rest are label matchers. When that first element equals the alert's own name, the alert is asked to be grouped into itself. The processing system rejects it with:

```
Couldn't create event due to error: Usage of current alert's trigger (D8RegistryNodeForeignRegistryConfig)
is forbidden in grouping to prevent circular dependencies!
```

The alert is then dropped rather than delivered, and the rejection is reported as a `BadAnnotations` exception — which is why this is worth catching before the rules ever reach a cluster.

**What it checks:**

1. Every alerting rule (a rule with an `alert` field) found in the module's `monitoring/prometheus-rules` files, and in any rendered `PrometheusRule` object
2. For each annotation whose key starts with `plk_create_group_if_not_exists__` or `plk_grouped_by__`, the group name — the value up to the first comma, trimmed — must differ from the alert's name
3. Recording rules are skipped: they have no `alert` field and are never grouped
4. Group names are compared exactly; a differently-cased name is a genuinely different trigger and is not reported

Both annotations of a broken pair are reported, so a partial fix does not leave one behind unnoticed, and a finding carries the annotation's line number.

Rule files are read as `*.yaml`, `*.yml` and `*.tpl`, matching the `**.{yaml,tpl}` glob `helm_lib_prometheus_rules` uses. Template files are frequently not valid YAML on their own; for those the rule falls back to a line scan that attributes each grouping annotation to the nearest preceding `- alert:` line.

Names built by a template are compared with substitution in mind. `- alert: {{ $controllerKind }}ImageAbsent` is the alert `DeploymentImageAbsent` once rendered for that kind, so a group named `DeploymentImageAbsent` collides with it and is reported, while an unrelated group such as `UnavailableImagesInNamespace` is not. When both the alert and the group are templated they render in the same context, so they are compared as plain text.

The rule reads the source files rather than relying on rendered objects alone, because `helm_lib_prometheus_rules` only emits `PrometheusRule` objects when `global.enabledModules` contains `operator-prometheus-crd`. On a full deckhouse lint that is not the case, no such object exists, and an object-only check would pass while the broken annotations sit in the files. A rule file that does not parse is skipped — that is the promtool check's finding, not this one's. Findings are deduplicated on the alert and annotation, so an alert reached through both paths is reported once.

**Why it matters:**

A self-grouping alert does not degrade gracefully. It is not delivered late or in the wrong group — it is not delivered at all, while the alerting system fills with `BadAnnotations` errors for every evaluation. Because the rules are valid YAML and pass `promtool`, nothing else in the pipeline catches this.

**Default level:**

This rule reports at `warn` by default. Most of what it checks is an exact comparison with no room for a false positive, but not all of it: a templated name is matched by pattern, and an alert behind a conditional is read whether or not it renders, so a finding can name a collision that never happens. A rule carries one impact, and it has to cover the inferred half. Raise it with `impact: error` where the modules use no templated alert names.

**Examples:**

❌ **Incorrect** - the group is named after the alert itself:

```yaml
- alert: D8RegistryDrainStuck
  expr: vector(1)
  annotations:
    plk_create_group_if_not_exists__d8_registry_drain_stuck: "D8RegistryDrainStuck,tier=cluster,prometheus=deckhouse"
    plk_grouped_by__d8_registry_drain_stuck: "D8RegistryDrainStuck,tier=cluster,prometheus=deckhouse"
```

✅ **Correct** - the alert is grouped into a group of its own name space:

```yaml
- alert: D8RegistryDrainStuck
  expr: vector(1)
  annotations:
    plk_create_group_if_not_exists__d8_registry_alerts: "D8RegistryAlerts,tier=cluster,prometheus=deckhouse"
    plk_grouped_by__d8_registry_alerts: "D8RegistryAlerts,tier=cluster,prometheus=deckhouse"
```

**Configuration:**

The severity lives in the `global` section, which is where per-rule `impact` is read from; a module's own `linters-settings` carries the exclusions. Both can sit in the same `.dmtlint.yaml`:

```yaml
# raise the rule from its warn default once your modules are clean
global:
  linters-settings:
    templates:
      rules:
        alert-grouping-annotations:
          impact: error

# silence individual alerts by name
linters-settings:
  templates:
    exclude-rules:
      alert-grouping-annotations:
        - D8RegistryDrainStuck
        - D8RegistryConfigInvalid
```

Because the default is pinned to `warn` rather than to the linter's impact, raising `templates.impact` alone does not raise this rule — set its own `impact` as above.

### grafana-dashboards

**Purpose:** Validates Grafana dashboard templates are properly structured and ensures the module's `monitoring.yaml` uses the correct Helm library helper for dashboard definitions.

**Description:**

Validates that modules with Grafana dashboards in the `monitoring/grafana-dashboards` folder have a properly configured `templates/monitoring.yaml` that uses the `helm_lib_grafana_dashboard_definitions` helper.

**What it checks:**

1. Module with `monitoring/grafana-dashboards` folder has `templates/monitoring.yaml`
2. `templates/monitoring.yaml` uses `helm_lib_grafana_dashboard_definitions` helper
3. Template content matches expected format

**Why it matters:**

Proper dashboard packaging ensures:
- Dashboards are correctly deployed as ConfigMaps
- Grafana can discover and load dashboards
- Dashboard updates are properly propagated
- Consistent dashboard management across modules

**Examples:**

❌ **Incorrect** - Missing monitoring.yaml:

```
monitoring/
└── grafana-dashboards/
    └── main.json
templates/
└── deployment.yaml
# ❌ Missing templates/monitoring.yaml
```

**Error:**
```
Error: Module with the 'monitoring' folder should have the 'templates/monitoring.yaml' file
```

❌ **Incorrect** - Wrong template content:

```yaml
# templates/monitoring.yaml
apiVersion: v1
kind: ConfigMap  # ❌ Manual ConfigMap creation
metadata:
  name: grafana-dashboards
data:
  main.json: |
    {{ .Files.Get "monitoring/grafana-dashboards/main.json" }}
```

**Error:**
```
Error: The content of the 'templates/monitoring.yaml' should be equal to:
{{- include "helm_lib_grafana_dashboard_definitions" . }}
```

✅ **Correct** - Proper dashboard template:

```yaml
# templates/monitoring.yaml
{{- include "helm_lib_grafana_dashboard_definitions" . }}
```

This helper automatically:
- Creates ConfigMap with dashboard JSON files
- Adds proper labels for Grafana discovery
- Handles multiple dashboards
- Sets correct namespace

✅ **Correct** - Multiple dashboards:

```
monitoring/
└── grafana-dashboards/
    ├── overview.json
    ├── detailed-metrics.json
    └── troubleshooting.json
```

```yaml
# templates/monitoring.yaml
{{- include "helm_lib_grafana_dashboard_definitions" . }}
```

All dashboards are automatically included.

✅ **Correct** - Recursive dashboard structure:

```
monitoring/
└── grafana-dashboards/
    ├── main/
    │   └── overview.json
    └── detailed/
        └── metrics.json
```

```yaml
# templates/monitoring.yaml
{{- include "helm_lib_grafana_dashboard_definitions_recursion" (list . "monitoring/grafana-dashboards") }}
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    grafana-dashboards:
      disable: true  # Disable rule completely
```

---

### cluster-domain

**Purpose:** Prevents hardcoding of the cluster domain (`cluster.local`) in templates. Ensures cluster domain is configurable to support custom cluster configurations and multi-cluster deployments.

**Description:**

Scans all template files (`.yaml`, `.yml`, `.tpl`, `.tpl.yaml`, `.tpl.yml`) for hardcoded `cluster.local` strings and recommends using the dynamic `.Values.global.clusterConfiguration.clusterDomain` value instead.

**What it checks:**

1. All files in `templates/` directory
2. Presence of hardcoded `cluster.local` string
3. Recommends using `.Values.global.clusterConfiguration.clusterDomain`

**Why it matters:**

Hardcoded cluster domains:
- Break in custom domain configurations
- Prevent multi-cluster deployments
- Make templates non-portable
- Cause DNS resolution failures

**Examples:**

❌ **Incorrect** - Hardcoded cluster.local:

```yaml
# templates/configmap.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: app-config
  namespace: d8-my-module
data:
  database_url: "postgres://db.d8-my-module.svc.cluster.local:5432/mydb"
  # ❌ Hardcoded cluster.local
```

**Error:**
```
Error: File contains hardcoded 'cluster.local' substring. Use '.Values.global.clusterConfiguration.clusterDomain' instead for dynamic cluster domain configuration.
Object: templates/configmap.yaml
```

❌ **Incorrect** - Hardcoded in service URL:

```yaml
# templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: worker
spec:
  template:
    spec:
      containers:
        - name: worker
          env:
            - name: API_ENDPOINT
              value: "http://api.d8-my-module.svc.cluster.local:8080"
              # ❌ Hardcoded cluster domain
```

**Error:**
```
Error: File contains hardcoded 'cluster.local' substring. Use '.Values.global.clusterConfiguration.clusterDomain' instead for dynamic cluster domain configuration.
Object: templates/deployment.yaml
```

✅ **Correct** - Dynamic cluster domain in ConfigMap:

```yaml
# templates/configmap.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: app-config
  namespace: d8-my-module
data:
  database_url: "postgres://db.d8-my-module.svc.{{ .Values.global.clusterConfiguration.clusterDomain }}:5432/mydb"
```

✅ **Correct** - Dynamic cluster domain in Deployment:

```yaml
# templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: worker
spec:
  template:
    spec:
      containers:
        - name: worker
          env:
            - name: API_ENDPOINT
              value: "http://api.d8-my-module.svc.{{ .Values.global.clusterConfiguration.clusterDomain }}:8080"
            - name: CLUSTER_DOMAIN
              value: {{ .Values.global.clusterConfiguration.clusterDomain | quote }}
```

✅ **Correct** - Using Helm helper for full URLs:

```yaml
# templates/_helpers.tpl
{{- define "my-module.serviceFQDN" -}}
{{- printf "%s.%s.svc.%s" .serviceName .namespace .Values.global.clusterConfiguration.clusterDomain -}}
{{- end -}}
```

```yaml
# templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: app
spec:
  template:
    spec:
      containers:
        - name: app
          env:
            - name: DATABASE_HOST
              value: {{ include "my-module.serviceFQDN" (dict "serviceName" "postgres" "namespace" "d8-my-module" "Values" .Values) }}
```

---

### registry

**Purpose:** Validates registry secret configuration for modules using custom container registries. Ensures modules properly configure both global and module-specific registry authentication.

**Description:**

Checks the `registry-secret.yaml` file for proper configuration of Docker registry credentials. When using global registry configuration, validates that module-specific registry configuration is also present.

**What it checks:**

1. Presence of `registry-secret.yaml` file (if it exists)
2. If file uses `.Values.global.modulesImages.registry.dockercfg`
3. Ensures corresponding module-specific `.Values.<moduleName>.registry.dockercfg` is also configured
4. Module name is converted to camelCase for values reference

**Why it matters:**

Proper registry configuration:
- Enables pulling from private registries
- Allows module-specific registry overrides
- Ensures authentication credentials are available
- Supports air-gapped deployments

**Examples:**

❌ **Incorrect** - Only global registry configured:

```yaml
# templates/registry-secret.yaml
{{- if .Values.global.modulesImages.registry.dockercfg }}
apiVersion: v1
kind: Secret
metadata:
  name: registry-secret
  namespace: d8-my-module
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: {{ .Values.global.modulesImages.registry.dockercfg }}
{{- end }}
```

**Error:**
```
Error: registry-secret.yaml file contains .Values.global.modulesImages.registry.dockercfg but missing .Values.myModule.registry.dockercfg
```

✅ **Correct** - Both global and module-specific registry:

```yaml
# templates/registry-secret.yaml
{{- if or .Values.global.modulesImages.registry.dockercfg .Values.myModule.registry.dockercfg }}
apiVersion: v1
kind: Secret
metadata:
  name: registry-secret
  namespace: d8-my-module
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: {{ .Values.myModule.registry.dockercfg | default .Values.global.modulesImages.registry.dockercfg }}
{{- end }}
```

✅ **Correct** - Module-specific registry only:

```yaml
# templates/registry-secret.yaml
{{- if .Values.myModule.registry.dockercfg }}
apiVersion: v1
kind: Secret
metadata:
  name: registry-secret
  namespace: d8-my-module
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: {{ .Values.myModule.registry.dockercfg }}
{{- end }}
```

✅ **Correct** - No registry-secret.yaml (uses default):

```
templates/
├── deployment.yaml
├── service.yaml
└── ...
# ✅ No registry-secret.yaml - uses cluster default
```

**Module Name Conversion:**

Module names are converted to camelCase for values:
- `my-module` → `myModule`
- `cert-manager` → `certManager`
- `ingress-nginx` → `ingressNginx`

---

### werf

**Purpose:** Validates that image names defined in the module's `images/*/werf.inc.yaml` files do not contain underscores. Underscores in image names break OCI/Docker image reference rules and can cause push/pull failures in some registries and tooling.

**Description:**

Scans only the module's `images/` directory. Each `images/<name>/werf.inc.yaml` file is rendered the same way the module's `.werf/images.yaml` would render it, split into individual documents, and for every document that defines an `image`, the rule checks that the image name does not contain an underscore (`_`). The repository-root `werf.yaml` and stages/base images defined outside the module are no longer scanned.

**What it checks:**

1. Every document in each `images/<name>/werf.inc.yaml` that has an `image` field
2. The `image` name does not contain the `_` character

**Why it matters:**

Underscores in image names:
- Are not valid in many container registry naming conventions
- Cause inconsistent behavior between registries and build tools
- Can lead to failed image pushes or pulls
- Make image references harder to predict and reuse

**Examples:**

❌ **Incorrect** - Image name with underscore:

```yaml
# images/app/werf.inc.yaml
image: my_module/app
git:
  - add: /src
    to: /app
```

**Error:**
```
Error: Image name "my_module/app" in images/app/werf.inc.yaml (document 1) must not contain underscores
```

✅ **Correct** - Image name without underscores:

```yaml
# images/app/werf.inc.yaml
image: my-module/app
git:
  - add: /src
    to: /app
```

✅ **Correct** - Multiple images:

```yaml
# images/app/werf.inc.yaml
---
image: my-module/app
git:
  - add: /src
    to: /app/src
---
image: my-module/exporter
git:
  - add: /exporter
    to: /app/exporter
```

---

### enabled-modules

**Purpose:** Detects usage of `.Values.global.enabledModules` in templates and encourages using `.Capabilities.APIVersions.Has` instead. Relying on the list of enabled modules couples a module to the presence of other modules, while capability checks are more robust and portable.

**Description:**

Scans all template files (`.yaml`, `.yml`, `.tpl`) in the `templates/` directory for the pattern `.Values.global.enabledModules | has "..."` and reports each occurrence as a warning.

**What it checks:**

1. All files in the `templates/` directory
2. Usage of `.Values.global.enabledModules | has "<module-name>"`

**Why it matters:**

Checking `enabledModules`:
- Couples modules to the presence of other modules
- Breaks when modules are renamed or split
- Is less reliable than checking for the actual API capabilities a module needs

**Examples:**

❌ **Incorrect** - Checking enabled modules:

```yaml
# templates/deployment.yaml
{{- if .Values.global.enabledModules | has "cni-cilium" }}
        env:
        - name: CILIUM_ENABLED
          value: "true"
{{- end }}
```

**Warning:**
```
Found usage of .Values.global.enabledModules | has "cni-cilium".
Consider using (.Capabilities.APIVersions.Has "group/version/Kind") instead.
```

✅ **Correct** - Checking API capabilities:

```yaml
# templates/deployment.yaml
{{- if .Capabilities.APIVersions.Has "cilium.io/v2/CiliumNetworkPolicy" }}
        env:
        - name: CILIUM_ENABLED
          value: "true"
{{- end }}
```

**Configuration:**

The rule supports excluding specific files and directories (paths are relative to the module root):

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      enabled-modules:
        files:
          - templates/legacy-deployment.yaml  # Exclude specific file
        directories:
          - templates/vendor/                 # Exclude entire directory
```

### crd-enabled-modules

**Purpose:** Flags deprecated references to standalone `<module>-crd` modules in `.Values.global.enabledModules` checks and offers an autofix that drops the `-crd` suffix. Starting from Deckhouse **v1.65.0** the standalone `*-crd` modules were removed ([deckhouse#9593 "Get rid of crd modules"](https://github.com/deckhouse/deckhouse/pull/9593)) — their CRDs are now installed automatically from the parent module's `crds/` directory, so checking for the `-crd` name is obsolete.

**Description:**

Scans all template files (`.yaml`, `.yml`, `.tpl`) in the `templates/` directory for the pattern `.Values.global.enabledModules | has "<name>-crd"` and reports each occurrence, suggesting the parent module name without the `-crd` suffix. Running `dmt lint --fix` rewrites the references automatically.

The rule is **version-gated**: it only runs for modules whose `module.yaml` `requirements.deckhouse` constraint starts at or above `1.65.0` (the release where the `-crd` modules were removed). Modules that still support older Deckhouse releases — or that declare no `requirements.deckhouse` — are left untouched, since the `-crd` module still exists on those versions.

**What it checks:**

1. All files in the `templates/` directory
2. Usage of `.Values.global.enabledModules | has "<module-name>-crd"`
3. Only for modules targeting Deckhouse `>= 1.65.0` via `requirements.deckhouse`

**Why it matters:**

- The standalone `*-crd` modules no longer exist as of Deckhouse v1.65.0; their CRDs ship with the parent module.
- The `-crd` tokens are kept in `enabledModules` only as a temporary backward-compatibility shim and are slated for removal, after which `has "<module>-crd"` will silently evaluate to `false`.
- Referencing the obsolete name is brittle and misleading.

**Examples:**

❌ **Incorrect** - Checking a removed `-crd` module:

```yaml
# templates/prometheus-rules.yaml
{{- if (.Values.global.enabledModules | has "operator-prometheus-crd") }}
# ...
{{- end }}
```

**Warning:**
```
Deprecated "operator-prometheus-crd" reference in .Values.global.enabledModules: standalone "-crd" modules were removed in Deckhouse v1.65.0, use "operator-prometheus" instead.
```

✅ **Correct** - Checking the parent module:

```yaml
# templates/prometheus-rules.yaml
{{- if (.Values.global.enabledModules | has "operator-prometheus") }}
# ...
{{- end }}
```

> **Note:** Deckhouse's recommended long-term replacement for CRD-presence detection is a capability check — `{{- if .Capabilities.APIVersions.Has "monitoring.coreos.com/v1/PodMonitor" }}` — see the [enabled-modules](#enabled-modules) rule. This rule performs the narrower, mechanical `-crd` → parent-module rename, which is always safe and autofixable.

**Autofix:**

`dmt lint --fix` rewrites every `has "<module>-crd"` in a file to `has "<module>"`, touching only the module-name text and leaving the rest of the file byte-for-byte identical. The fix is idempotent, so re-running it is a no-op.

**Configuration:**

The rule reports findings at `warn` level by default (the `-crd` tokens still resolve via a backward-compatibility shim, so it is a deprecation rather than a hard error). Override the severity per module or globally via `impact`:

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    rules:
      crd-enabled-modules:
        impact: warn   # error | warn (default: warn)
```

### webhook-configuration-annotations

**Purpose:** Ensures every `ValidatingWebhookConfiguration` and `MutatingWebhookConfiguration` has at least one ordering annotation: `werf.io/weight` or an annotation with the `werf.io/deploy-dependency-` prefix (e.g. `werf.io/deploy-dependency-deployment`, `werf.io/deploy-dependency-service`). These annotations control werf deploy ordering: `werf.io/deploy-dependency-*` declares a dependency on another resource (the recommended approach), while `werf.io/weight` sets explicit ordering priority.

**Description:**

Iterates all parsed Kubernetes resources, filters for webhook configuration kinds, and checks that each webhook configuration declares its position in the deploy order via annotations. Without these annotations, webhook configurations may deploy in an undefined order, potentially causing cluster API disruptions.

**What it checks:**

1. Every `ValidatingWebhookConfiguration` has either `werf.io/weight` or an annotation starting with `werf.io/deploy-dependency-`
2. Every `MutatingWebhookConfiguration` has either `werf.io/weight` or an annotation starting with `werf.io/deploy-dependency-`
3. Note: `werf.io/deploy-on` alone is not sufficient — it controls deploy *stages*, not deploy *ordering*
4. Resources with neither annotation are reported as errors (configurable via `impact`, set to `warn` to downgrade)

**Why it matters:**

Webhook backing services (its Deployment, Service, etc) should be deployed before the webhook itself (MutatingWebhookConfiguration or ValidationWebhookConfiguration). Otherwise, if the module rollout was not finished properly (network issues, OOM and so on), the cluster might be left in a state where webhook is deployed, but has no backing services. And if so, resources that this webhook validates/mutates could not be created or updated anymore. To avoid this, deployment order of the webhook and its backing services must be enforced via annotations.

**Examples:**

❌ **Incorrect** - Webhook configuration without ordering annotations:

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: my-webhook
webhooks:
  - name: check.example.com
    clientConfig:
      service:
        name: my-service
        namespace: d8-my-module
    rules:
      - operations: ["CREATE", "UPDATE"]
        apiGroups: [""]
        apiVersions: ["v1"]
        resources: ["pods"]
```

**Error:**
```
ValidatingWebhookConfiguration "my-webhook" must have either "werf.io/deploy-dependency" or "werf.io/weight" annotation
```

✅ **Correct** - With deploy ordering annotations:

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: my-webhook
  annotations:
    werf.io/deploy-dependency-deployment: state=ready,kind=Deployment,name=my-app,namespace=d8-my-module
    werf.io/deploy-dependency-service: state=present,kind=Service,name=my-svc,namespace=d8-my-module
webhooks:
  - name: check.example.com
    ...
```

✅ **Correct** - With weight annotation only:

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: my-webhook
  annotations:
    werf.io/weight: "10"
webhooks:
  - name: check.example.com
    ...
```

**Configuration:**

The rule defaults to `warning` level and can be configured via global or module `.dmtlint.yaml`.

**Impact level** — set the severity of the check:

```yaml
# .dmtlint.yaml (global) or <module>/.dmtlint.yaml
linters-settings:
  templates:
    rules:
      webhook-configuration-annotations:
        impact: warn  # error | warn (default: error)
```

**Excluding resources** — skip specific webhook configurations by kind and name:

```yaml
# .dmtlint.yaml (global) or <module>/.dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      webhook-configuration-annotations:
        - kind: ValidatingWebhookConfiguration
          name: istio-sidecar-injector     # managed externally by istio operator
        - kind: MutatingWebhookConfiguration
          name: cert-manager-webhook       # managed externally by cert-manager operator
```

---

### mount-points

**Purpose:** Ensures that all directories listed in `mount-points.yaml` files are actually used as `volumeMount.mountPath` in at least one pod controller (Deployment, StatefulSet, or DaemonSet). This prevents containerd v2 from crashing when trying to mount into a non-existent directory.

**Description:**

Recursively searches the module directory for `mount-points.yaml` files (typically located under `images/<container-name>/`). Each file declares a list of directories that the container expects to have available for mounting. The rule verifies that every declared directory appears as a `mountPath` in at least one pod controller's volume mount (including init containers).

**What it checks:**

1. All `mount-points.yaml` files found recursively in the module directory
2. Every directory listed under `dirs:` is present as `volumeMounts[].mountPath` in at least one Deployment, StatefulSet, or DaemonSet
3. Both main containers and init containers are checked
4. Trailing slashes are normalized for comparison

**Why it matters:**

containerd v2 fails critically if a directory specified as a mount point has not been created and something attempts to mount into it. Keeping `mount-points.yaml` in sync with actual template usage prevents runtime container crashes.

**Examples:**

mount-points.yaml (`images/app/mount-points.yaml`):
```yaml
dirs:
  - /etc/app
  - /etc/app/certs
```

❌ **Incorrect** - Directory not referenced in any template:

`/etc/app/certs` is declared in `mount-points.yaml` but no pod controller uses it as a mountPath.

**Warning:**
```
mount-points.yaml references dir "/etc/app/certs" which is not used as a mountPath in any pod controller
```

✅ **Correct** - All directories used in templates:

```yaml
# templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
spec:
  template:
    spec:
      containers:
      - name: app
        volumeMounts:
        - name: config
          mountPath: /etc/app
        - name: certs
          mountPath: /etc/app/certs
```

**Configuration:**

The rule supports excluding specific directories from the check:

```yaml
# dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      mount-points:
        - /etc/ignore-this-dir  # Exclude specific directory
        - /run/secrets/         # Exclude entire tree (pod managed outside Helm)
        - /var/run/secrets/istiod  # Exclude single path
```

**When to exclude:** Pods managed outside Helm (operators, mutating webhooks, static pods, bashible) have `volumeMounts` that are not present in Helm templates. Directories from `mount-points.yaml` for these containers will produce false positives — exclude them with the corresponding paths.

---

### certificate-gateway-issuer

**Purpose:** Ensures Certificates never pin `issuerRef.name` to a letsencrypt ClusterIssuer, so the issuer configured in `https.certManager.clusterIssuerName` (globally or for the module) is the one actually used.

**Description:**

A hardcoded issuer such as `{{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}` or `letsencrypt` locks the module to letsencrypt: a cluster that configures another ClusterIssuer (a DNS-01 one, a corporate CA, etc.) still gets letsencrypt certificates. Only the built-in letsencrypt issuers need the `-gateway-<gateway name>` suffix for Gateway API, so the suffix must be added conditionally — which is what the lib_helm helper does.

The rule scans the raw text of the templates rather than the rendered manifests: Certificates are usually wrapped in Helm conditionals (HTTPS mode, Ingress or Gateway API enabled) that the default lint values do not satisfy, so most of them never reach the rendered output.

**What it checks:**

1. Template files under `templates/` (`.yaml`, `.yml`, `.tpl`), including Certificates under Helm conditionals and in `define` blocks
2. Every YAML document with `kind: Certificate`
3. Every `issuerRef.name` value (all branches of a conditional inside `issuerRef`, and an inline `issuerRef: {...}`) must not contain `letsencrypt`
4. A value that uses a template variable (`{{ $issuerName }}`) is resolved through the variable's assignments earlier in the same file, following variable-to-variable assignments; an assignment with a `letsencrypt` literal on its right-hand side is reported. Comparisons such as `eq $issuerName "letsencrypt"` are not assignments and are allowed
5. Helm comments (`{{/* ... */}}`) and YAML comments are ignored

**Why it matters:**

Hardcoded letsencrypt issuer names:
- Ignore the ClusterIssuer configured by the cluster administrator
- Break modules in clusters without internet access or with a custom CA
- Bypass the shared lib_helm naming convention for Gateway API ClusterIssuers

**Examples:**

❌ **Incorrect** - Hardcoded letsencrypt issuer (flagged even though the Certificate is under a conditional):

```yaml
# templates/certificate.yaml
{{- if (include "helm_lib_module_gateway_enabled" .) }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}
    kind: ClusterIssuer
{{- end }}
```

**Error:**
```
Certificate issuerRef.name is pinned to the letsencrypt ClusterIssuer, so the ClusterIssuer configured in https.certManager.clusterIssuerName (globally or for the module) is never used: for Gateway API use {{ include "helm_lib_module_https_cert_manager_cluster_issuer_name_for_gateway_api" . }} (requires lib_helm v1.72.10+), or take {{ include "helm_lib_module_https_cert_manager_cluster_issuer_name" . }} and add the "-gateway-<gateway name>" suffix only inside {{- if or (eq $issuerName "letsencrypt") (eq $issuerName "letsencrypt-staging") }}; for Ingress use {{ include "helm_lib_module_https_cert_manager_cluster_issuer_name" . }}. Both helpers fail to render unless the https mode is CertManager, so keep the Certificate under {{- if eq (include "helm_lib_module_https_mode" .) "CertManager" }}
```

The same error is reported for `name: letsencrypt`, `name: letsencrypt-gateway-{{ $moduleGateway.name }}`, or `name: {{ $issuerName }}` after `{{- $issuerName := printf "letsencrypt-gateway-%s" $moduleGateway.name }}`.

Both helpers below read `https.certManager.clusterIssuerName` and fail to render (`nil pointer evaluating interface {}.clusterIssuerName`) when the https mode is `Disabled`, `CustomCertificate` or `OnlyInURI`, so the Certificate must stay under the `CertManager` mode check.

✅ **Correct** - Use the lib_helm helper (lib_helm v1.72.10+):

```yaml
# templates/certificate.yaml
{{- if and (eq (include "helm_lib_module_gateway_enabled" .) "true") (eq (include "helm_lib_module_https_mode" .) "CertManager") }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ include "helm_lib_module_https_cert_manager_cluster_issuer_name_for_gateway_api" . }}
    kind: ClusterIssuer
{{- end }}
```

✅ **Correct** - Add the Gateway API suffix only to the built-in letsencrypt issuers:

```yaml
# templates/certificate.yaml
{{- $moduleGateway := dict }}
{{- include "helm_lib_module_gateway" (list . $moduleGateway) }}
{{- if and (eq (include "helm_lib_module_gateway_enabled" .) "true") (eq (include "helm_lib_module_https_mode" .) "CertManager") }}
{{- $issuerName := include "helm_lib_module_https_cert_manager_cluster_issuer_name" . }}
{{- if or (eq $issuerName "letsencrypt") (eq $issuerName "letsencrypt-staging") }}
  {{- $issuerName = printf "%s-gateway-%s" $issuerName $moduleGateway.name }}
{{- end }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ $issuerName }}
    kind: ClusterIssuer
{{- end }}
```

✅ **Correct** - Ingress Certificates take the configured issuer as is:

```yaml
# templates/certificate.yaml
{{- if and (eq (include "helm_lib_module_ingress_enabled" .) "true") (eq (include "helm_lib_module_https_mode" .) "CertManager") }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: ingress-cert
spec:
  issuerRef:
    name: {{ include "helm_lib_module_https_cert_manager_cluster_issuer_name" . }}
    kind: ClusterIssuer
{{- end }}
```

With a gateway `main` configured, the forms above resolve the issuer as follows (rendered with lib_helm 1.72.34):

| `clusterIssuerName` | Gateway API helper / conditional suffix | Ingress helper | Hardcoded `printf "letsencrypt-gateway-%s"` |
|---|---|---|---|
| `letsencrypt` | `letsencrypt-gateway-main` | `letsencrypt` | `letsencrypt-gateway-main` |
| `letsencrypt-staging` | `letsencrypt-staging-gateway-main` | `letsencrypt-staging` | `letsencrypt-gateway-main` ❌ |
| `corp-ca` (or a module-level override) | `corp-ca` | `corp-ca` | `letsencrypt-gateway-main` ❌ |

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      certificate-gateway-issuer:
        - kind: Certificate
          name: gateway-cert
```

`name` is the Certificate's `metadata.name` exactly as written in the template, e.g. `{{ .Chart.Name }}-gateway-cert` for a templated name.

---

### openapi-values-quote

**Purpose:** Ensures that module OpenAPI string values with no validation keyword (`pattern`, `enum`, or `format`) are always quoted when rendered into templates. An unconstrained string can contain characters that break YAML or silently change the parsed type (for example `123`, `true`, `on`, a value with a leading `0`, or one containing `:` or `#`), so it must be quoted at the point of use.

**Description:**

The rule reads the module value schema (`openapi/values.yaml` and `openapi/config-values.yaml`), collects every value path whose type resolves to a **string with no `pattern`, `enum`, or `format`**, and then checks the module `templates/` for usages of those values. A usage that is rendered as a bare YAML value — not piped through a YAML-safe function, and not wrapped in quotes — is reported.

Both the direct form `.Values.<moduleName>.<path>` and the root-scoped `$.Values.<moduleName>.<path>` form (used inside `range`/`with` blocks) are recognised.

**What counts as a string:**

- a direct `type: string` property;
- a nullable string (`type: ["string", "null"]`);
- a string reached through `$ref`, `allOf`, `oneOf`, or `anyOf`;
- items of a string array (`type: array` with `items: {type: string}`), checked through `range` (`{{ range … }}{{ . }}{{ end }}`);
- a string sub-field (at any depth) of an array-of-objects element, checked through a named range: `{{ range $s := .Values.mod.servers }}{{ $s.host }}{{ end }}` (and the dot-binding form `{{ range .Values.mod.servers }}{{ .host }}{{ end }}`);
- an element of a string-array sub-field, checked through a nested range (range-in-range) at any nesting depth: `{{ range $s := .Values.mod.servers }}{{ range $a := $s.aliases }}{{ $a }}{{ end }}{{ end }}`;
- values of a string map (`type: object` with `additionalProperties: {type: string}`), checked through `{{ range $k, $v := .Values.mod.labels }}{{ $v }}{{ end }}` (a map of objects works too, via `{{ $v.field }}`);
- elements of an array of string arrays (`items: {type: array, items: {type: string}}`), checked through a nested range;
- a string scoped by `with`, both over a scalar (`{{ with .Values.mod.foo }}{{ . }}{{ end }}`) and over a single object (`{{ with .Values.mod.db }}{{ .host }}{{ end }}`);
- a value copied into a template variable and then emitted (`{{ $x := .Values.mod.foo }}… {{ $x }}`), including aliases of loop element variables and an array bound to a variable and later ranged (`{{ $x := .Values.mod.list }}{{ range $x }}{{ . }}{{ end }}`);
- a value scoped by `with` over an object **variable** (`{{ with $s }}{{ .host }}{{ end }}`);
- a value passed to a **module-defined** template that renders it unquoted (`{{ include "mymod.env" .Values.mod.config }}` where `define "mymod.env"` emits `{{ .value }}` or ranges `{{ range .items }}{{ . }}{{ end }}` unquoted), followed transitively across the module's own `define`/`include` chain. External templates (helm_lib, …) are not inspected, so this never fires on them.

**What makes a string safe (not reported):**

- it declares a `pattern`, an `enum`, or a `format` in the schema (note: `minLength`/`maxLength` do **not** exempt it — they don't restrict the character set); **or**
- every template usage wraps it in literal `"…"`/`'…'`, or pipes it through a function whose output is always YAML-safe: `quote`, `squote`, `toJson`/`toRawJson`, `toYaml`, `b64enc`/`b32enc`, `sha1sum`/`sha256sum`/`sha512sum`/`adler32sum` (and their `must…` variants), or `printf` with a `%q` verb.

The rule reports both a **standalone** value (`key: {{ … }}` / `- {{ … }}`, fix: add `| quote`) and a value **embedded** in a larger unquoted scalar (`host: prefix-{{ … }}`, fix: wrap the whole value in quotes) — the message tells you which fix applies. A risky value passed to a common passthrough function — a string transform (`{{ printf "%s" .Values.mod.foo }}`, `{{ upper $v }}`) or an array/map element accessor (`{{ index .Values.mod.list 0 }}`) — is reported as well, for both `.Values` references and variables. A value used only in a condition (`{{ if … }}`) is not a rendered value and is not reported.

**Known limitations (not reported):**

- a value inside a YAML block scalar (`|` / `>`), where it is already part of a string and must **not** be quoted;
- a value passed to a function that is **not** in the recognised transform/accessor set, nested inside another call (`{{ printf "%s" (index .Values.mod.list 0) }}`), or used as the **subject** of `with`/`range` (`{{ with (index .Values.mod.servers 0) }}`);
- a value a module `define` renders **through a function** (e.g. `{{ printf "%s" . }}` inside the define — only direct `{{ . }}` / `{{ .field }}` / `{{ range .field }}` forms are traced);
- a value passed to an **external** template (helm_lib and other charts, whose bodies are not scanned);
- a map **key** emitted as `{{ $k }}:` (indistinguishable from a numeric array index without extra type info);
- the values of a **nested map** (`additionalProperties` whose value is itself a map);
- a value reached through **dynamic access** (`dig` / `get` / `pluck`, or a `dict` built inline and passed on);
- a `{{ … }}` action that spans multiple physical lines.

**Why it matters:**

Rendering an unconstrained string unquoted is a classic source of broken manifests and subtle type bugs: a value like `123456` becomes an integer, `true`/`no` becomes a boolean, and a value containing `:` or a leading `@` can make the document fail to parse. A schema `pattern`/`enum`/`format` already guarantees the value is safe; without one, the template must quote it.

**Examples:**

Given the module schema:

```yaml
# openapi/config-values.yaml
type: object
properties:
  greeting:            # no pattern -> must be quoted in templates
    type: string
  code:                # constrained -> quoting not required
    type: string
    pattern: '^[a-z]+$'
```

❌ **Incorrect** — pattern-less string rendered unquoted:

```yaml
# templates/configmap.yaml
data:
  greeting: {{ .Values.myModule.greeting }}
```

✅ **Correct** — quote the value:

```yaml
# templates/configmap.yaml
data:
  greeting: {{ .Values.myModule.greeting | quote }}
  # or: greeting: "{{ .Values.myModule.greeting }}"
```

For string arrays, quote each element inside the loop:

```yaml
args:
{{- range .Values.myModule.extraArgs }}
  - {{ . | quote }}
{{- end }}
```

For arrays of objects, quote each risky string sub-field of the element:

```yaml
hosts:
{{- range $s := .Values.myModule.servers }}
  - host: {{ $s.host | quote }}   # host has no pattern/enum/format -> quote it
    zone: {{ $s.zone }}           # zone is an enum -> fine as is
{{- end }}
```

**Configuration:**

Exclude specific value paths from the check. An exclude is matched by **exact string equality** (not by prefix) against the **path relative to the module values root** — that is, the `'.Values.<moduleName>.<path>'` shown in the finding with its leading `.Values.<moduleName>.` stripped. `[]` appears in that path only for a sub-field of an array-of-objects element (`servers[].host`) or an element of a nested array (`matrix[]`); a plain string array or string map has no `[]` — it is excluded by its own path, which also covers its elements/values:

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      openapi-values-quote:
        - internal.someLegacyField   # a scalar path
        - extraArgs                  # a string array — also excludes its elements
        - labels                     # a string map — also excludes its values
        - servers[].host             # a sub-field of an array-of-objects element
        - servers[].zone             # exact match: list each sub-field separately
```

Because matching is exact (not prefix), a bare `servers` excludes nothing — the array-of-objects itself is never rendered as a scalar, so no finding ever has that exact path. To silence a whole array-of-objects, list each `servers[].<field>` path you want to exclude.

The finding severity is configured separately with `impact` (default `error`); see [Per-Rule Impact Levels](#per-rule-impact-levels).


## Configuration

The Templates linter can be configured at the module level with rule-specific settings and exclusions.

### Module-Level Settings

Configure the overall impact level and individual rule toggles:

```yaml
# dmtlint.yaml
linters-settings:
  templates:
    # Overall impact level
    impact: error  # Options: error, warning, info, ignored
    
    # Disable specific rules
    grafana-dashboards:
      disable: true
    
    prometheus-rules:
      disable: true

    exclude-rules:
      certificate-gateway-issuer:
        - kind: Certificate
          name: gateway-cert
```

### Per-Rule Impact Levels

Each rule can override the overall impact level individually via the `rules` block:

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    rules:
      vpa:
        impact: warning
      pdb:
        impact: error
      ingress:
        impact: warning
      httproute:
        impact: error
      prometheus-rules:
        impact: info
      grafana-dashboards:
        impact: info
      kube-rbac-proxy:
        impact: error
      service-port:
        impact: warning
      cluster-domain:
        impact: warning
      registry:
        impact: error
      enabled-modules:
        impact: warning
      webhook-configuration-annotations:
        impact: error
      openapi-values-quote:
        impact: error
      certificate-gateway-issuer:
        impact: warning
```

### Rule-Level Exclusions

Configure exclusions for specific rules:

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      # VPA exclusions (by kind and name)
      vpa:
        - kind: Deployment
          name: standby-holder-name
        - kind: StatefulSet
          name: temporary-workload
      
      # PDB exclusions (by kind and name)
      pdb:
        - kind: Deployment
          name: single-replica-app
        - kind: StatefulSet
          name: test-database
      
      # Ingress exclusions (by kind and name)
      ingress:
        - kind: Ingress
          name: dashboard
        - kind: Ingress
          name: legacy-api

      # HTTPRoute exclusions — Ingresses that are not yet required to have a Gateway API companion
      httproute:
        - kind: Ingress
          name: legacy-webhook
        - kind: Ingress
          name: internal-only

      # Certificate Gateway issuer exclusions (by kind and name)
      certificate-gateway-issuer:
        - kind: Certificate
          name: legacy-gateway-cert

      # Service port exclusions (by service name and port name)
      service-port:
        - name: d8-control-plane-apiserver
          port: https
        - name: legacy-service
          port: http
      
      # kube-rbac-proxy exclusions (by namespace)
      kube-rbac-proxy:
        - d8-system
        - d8-test-namespace

      # enabled-modules exclusions (by file and directory, relative to module root)
      enabled-modules:
        files:
          - templates/legacy-deployment.yaml
        directories:
          - templates/vendor/

      # webhook-configuration-annotations exclusions (by kind and name)
      webhook-configuration-annotations:
        - kind: ValidatingWebhookConfiguration
          name: istio-sidecar-injector
        - kind: MutatingWebhookConfiguration
          name: cert-manager-webhook

      # openapi-values-quote exclusions (by value path, relative to the module values root)
      openapi-values-quote:
        - internal.someLegacyField
        - extraArgs
```

### Complete Configuration Example

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    # Global impact level
    impact: error
    
    # Disable monitoring rules during development
    grafana-dashboards:
      disable: false
    
    prometheus-rules:
      disable: false
    
    # Rule-specific impact levels
    rules:
      webhook-configuration-annotations:
        impact: warn  # downgrade from default error to warn

    # Rule-specific exclusions
    exclude-rules:
      vpa:
        - kind: Deployment
          name: test-deployment
        - kind: DaemonSet
          name: log-collector
      
      pdb:
        - kind: Deployment
          name: single-pod-app
      
      ingress:
        - kind: Ingress
          name: internal-dashboard

      certificate-gateway-issuer:
        - kind: Certificate
          name: internal-dashboard-cert
      
      service-port:
        - name: apiserver
          port: https
        - name: webhook-service
          port: webhook
      
      kube-rbac-proxy:
        - d8-development

      webhook-configuration-annotations:
        - kind: ValidatingWebhookConfiguration
          name: istio-sidecar-injector
```

### Configuration in Module Directory

Place `.dmtlint.yaml` in your module directory for module-specific settings:

```yaml
# modules/my-module/.dmtlint.yaml
linters-settings:
  templates:
    impact: warning  # More lenient for this module
    
    grafana-dashboards:
      disable: true  # No dashboards yet
    
    exclude-rules:
      vpa:
        - kind: Deployment
          name: experimental-feature
```

## Common Issues

### Issue: VPA not found for controller

**Symptom:**
```
Error: No VPA is found for object
```

**Cause:** Deployment, DaemonSet, or StatefulSet missing corresponding VerticalPodAutoscaler.

**Solutions:**

1. **Create VPA for the controller:**

   ```yaml
   apiVersion: autoscaling.k8s.io/v1
   kind: VerticalPodAutoscaler
   metadata:
     name: my-app
     namespace: d8-my-module
   spec:
     targetRef:
       apiVersion: apps/v1
       kind: Deployment
       name: my-app
     updatePolicy:
       updateMode: Recreate
     resourcePolicy:
       containerPolicies:
         - containerName: "*"
           minAllowed:
             cpu: 10m
             memory: 50Mi
           maxAllowed:
             cpu: 1000m
             memory: 1Gi
   ```

2. **Exclude the controller from VPA validation:**

   ```yaml
   # .dmtlint.yaml
   linters-settings:
     templates:
       exclude-rules:
         vpa:
           - kind: Deployment
             name: my-app
   ```

### Issue: Container missing in VPA resourcePolicy

**Symptom:**
```
Error: The container should have corresponding VPA resourcePolicy entry
Object: Deployment/my-app ; container = sidecar
```

**Cause:** VPA resourcePolicy doesn't include all containers from the pod template.

**Solutions:**

1. **Add missing container to VPA:**

   ```yaml
   resourcePolicy:
     containerPolicies:
       - containerName: app
         minAllowed:
           cpu: 10m
           memory: 50Mi
         maxAllowed:
           cpu: 500m
           memory: 500Mi
       - containerName: sidecar  # Add missing container
         minAllowed:
           cpu: 5m
           memory: 20Mi
         maxAllowed:
           cpu: 100m
           memory: 100Mi
   ```

2. **Use wildcard for all containers:**

   ```yaml
   resourcePolicy:
     containerPolicies:
       - containerName: "*"  # Matches all containers
         minAllowed:
           cpu: 10m
           memory: 50Mi
         maxAllowed:
           cpu: 1000m
           memory: 1Gi
   ```

### Issue: PDB not found for controller

**Symptom:**
```
Error: No PodDisruptionBudget found for controller
```

**Cause:** Deployment or StatefulSet missing PodDisruptionBudget.

**Solutions:**

1. **Create PDB:**

   ```yaml
   apiVersion: policy/v1
   kind: PodDisruptionBudget
   metadata:
     name: my-app-pdb
     namespace: d8-my-module
   spec:
     minAvailable: 1
     selector:
       matchLabels:
         app: my-app
   ```

2. **Exclude from PDB validation:**

   ```yaml
   # .dmtlint.yaml
   linters-settings:
     templates:
       exclude-rules:
         pdb:
           - kind: Deployment
             name: my-app
   ```

### Issue: PDB selector doesn't match pod labels

**Symptom:**
```
Error: No PodDisruptionBudget matches pod labels of the controller
Value: app=my-app,version=v1
```

**Cause:** PDB selector doesn't match all pod template labels.

**Solutions:**

1. **Fix PDB selector to match pod labels:**

   ```yaml
   # Deployment labels
   template:
     metadata:
       labels:
         app: my-app
         version: v1
   
   # PDB selector should match
   spec:
     selector:
       matchLabels:
         app: my-app
         version: v1
   ```

2. **Use subset of labels in PDB:**

   ```yaml
   # PDB can match subset of pod labels
   spec:
     selector:
       matchLabels:
         app: my-app  # Just match app label
   ```

### Issue: Service using numeric target port

**Symptom:**
```
Error: Service port must use a named (non-numeric) target port
Object: Service/web-service ; port = http
Value: 8080
```

**Cause:** Service targetPort is numeric instead of named.

**Solutions:**

1. **Change to named port:**

   ```yaml
   # Service
   ports:
     - name: http
       port: 80
       targetPort: http  # Use name
   
   # Pod
   containers:
     - name: app
       ports:
         - name: http  # Define name
           containerPort: 8080
   ```

### Issue: Missing kube-rbac-proxy CA certificate

**Symptom:**
```
Error: All system namespaces should contain kube-rbac-proxy CA certificate.
Object: namespace = d8-my-module
```

**Cause:** Namespace missing required ConfigMap for kube-rbac-proxy.

**Solutions:**

1. **Use Helm library helper:**

   ```yaml
   {{- include "helm_lib_kube_rbac_proxy_ca_certificate" . }}
   ```

2. **Exclude namespace from validation:**

   ```yaml
   # .dmtlint.yaml
   linters-settings:
     templates:
       exclude-rules:
         kube-rbac-proxy:
           - d8-my-module
   ```

### Issue: Unguarded Ingress snippet annotation

**Symptom:**
```
Error: Ingress annotation "nginx.ingress.kubernetes.io/configuration-snippet" is discouraged to use in DKP modules: snippet annotations may only be used to support legacy versions of the ingress-nginx controller or in user namespaces when the user explicitly allows them at the controller level.
```

**Cause:** The Ingress uses a snippet annotation in a module template without
a version conditional, so it would also be applied to controllers that support
the additional validated annotations. Users may enable snippets explicitly in
their own namespaces, but module templates cannot rely on that.

**Solutions:**

1. **Guard the snippet with the ingress-nginx annotations version switch**
   (requires lib_helm v1.72.30+):

   ```yaml
   annotations:
   {{- if include "helm_lib_module_ingress_nginx_annotations_version_ge" (list $ "1.3.0") }}
       nginx.ingress.kubernetes.io/configuration-snippet: |
         # legacy directives
   {{- end }}
   ```

2. **Migrate the snippet directives to the supported annotations or other
   Kubernetes resources, then remove the snippet annotation.** Guarding the
   snippet does not replace the discouraged directives. See the
   [ingress-nginx FAQ](https://deckhouse.io/modules/ingress-nginx/alpha/faq.html#additional-ingress-annotations)
   for the replacement annotations.

3. **Temporarily exclude the Ingress if no safe migration is available:**

   ```yaml
   # .dmtlint.yaml
   linters-settings:
     templates:
       exclude-rules:
         ingress:
           - kind: Ingress
             name: dashboard
         # Or exclude the whole template file/directory
         ingress-paths:
           files:
             - templates/dashboard-ingress.yaml
           directories:
             - templates/legacy
   ```

### Issue: Ingress requires a matching HTTPRoute

**Symptom:**
```
Error: Ingress "my-app" requires a matching HTTPRoute with the same app label, but none was found
```

**Cause:** A module ships an Ingress but no `HTTPRoute` with the same `app` label exists in the templates.

**Solutions:**

1. **Add an HTTPRoute and a ListenerSet** (preferred — full Gateway API compliance):

   ```yaml
   # templates/httproute.yaml
   apiVersion: gateway.networking.k8s.io/v1
   kind: HTTPRoute
   metadata:
     name: my-app
     namespace: d8-my-module
     labels:
       app: my-app  # Must match the Ingress app label
   spec:
     parentRefs:
       - name: d8-alb-listener
     rules:
       - matches:
           - path:
               type: PathPrefix
               value: /
         backendRefs:
           - name: my-app
             port: 80
   ---
   # templates/listenerset.yaml
   apiVersion: gateway.networking.k8s.io/v1
   kind: ListenerSet
   metadata:
     name: d8-alb-listener
     namespace: d8-my-module
   spec:
     parentRef:
       name: default
       namespace: d8-alb
     listeners:
       - name: http
         protocol: HTTP
         port: 80
   ```

2. **Exclude the Ingress temporarily** (only when migration is genuinely blocked):

   ```yaml
   # .dmtlint.yaml
   linters-settings:
     templates:
       exclude-rules:
         httproute:
           - kind: Ingress
             name: my-app
   ```

### Issue: HTTPRoute parentRefs do not reference any ListenerSet

**Symptom:**
```
Error: HTTPRoute "my-app" is invalid for Ingress migration:
       spec.parentRefs does not reference any ListenerSet found in module templates
```

**Cause:** The HTTPRoute exists and matches the Ingress `app` label, but its `spec.parentRefs` either is empty or names a gateway that is not defined as a `ListenerSet` in the module.

**Solutions:**

1. **Add a ListenerSet to the module and reference it**:

   ```yaml
   # templates/listenerset.yaml
   apiVersion: gateway.networking.k8s.io/v1
   kind: ListenerSet
   metadata:
     name: d8-alb-listener   # ← this name must appear in parentRefs
     namespace: d8-my-module
   spec:
     parentRef:
       name: default
       namespace: d8-alb
     listeners:
       - name: http
         protocol: HTTP
         port: 80
   ```

   ```yaml
   # templates/httproute.yaml (excerpt)
   spec:
     parentRefs:
       - name: d8-alb-listener  # ← matches ListenerSet above
   ```

2. **Exclude the Ingress** if a ListenerSet cannot be provided yet:

   ```yaml
   # .dmtlint.yaml
   linters-settings:
     templates:
       exclude-rules:
         httproute:
           - kind: Ingress
             name: my-app
   ```

### Issue: Invalid Prometheus rules

**Symptom:**
```
Error: Promtool check failed for Prometheus rule: unclosed left bracket
```

**Cause:** PromQL syntax error in Prometheus rules.

**Solutions:**

1. **Fix PromQL expression:**

   ```yaml
   # Before (incorrect)
   expr: rate(errors_total[5m) > 0.05
   
   # After (correct)
   expr: rate(errors_total[5m]) > 0.05
   ```

2. **Test rules locally:**

   ```bash
   promtool check rules monitoring/prometheus-rules/*.yaml
   ```

### Issue: Hardcoded cluster domain

**Symptom:**
```
Error: File contains hardcoded 'cluster.local' substring. Use '.Values.global.clusterConfiguration.clusterDomain' instead
Object: templates/configmap.yaml
```

## Grafana Dashboard Validation Rules

The linter now includes comprehensive validation for Grafana dashboards based on best practices from the Deckhouse project:

### Deprecated Panel Types

- **graph** → **timeseries**: The `graph` panel type is deprecated and should be replaced with `timeseries`
- **flant-statusmap-panel** → **state-timeline**: The custom statusmap panel should use the standard `state-timeline` panel

### Deprecated Intervals

- **interval_rv**, **interval_sx3**, **interval_sx4**: These custom intervals are deprecated and should be replaced with Grafana's built-in `$__rate_interval` variable

### Legacy Alert Rules

- **Built-in alerts**: Panels with embedded alert rules should use external Alertmanager instead of Grafana's built-in alerting

### Datasource Validation

- **Legacy format**: Detects old datasource UID formats that need to be resaved with newer Grafana versions
- **Hardcoded UIDs**: Identifies hardcoded datasource UIDs that should use Grafana variables
- **Prometheus UIDs**: Ensures Prometheus datasources use recommended UID patterns (`$ds_prometheus` or `${ds_prometheus}`)

### Template Variables

- **Required variable**: Ensures dashboards contain the required `ds_prometheus` variable of type `datasource`
- **Query variables**: Validates that query variables use recommended datasource UIDs

### schema-validation

**Purpose:** Checks every rendered **standard Kubernetes** resource against the
API it targets, catching fields of the wrong type and fields the API does not
declare at lint time — before the resource is ever applied to a cluster.

**Description:**

After the module's templates are rendered, each resulting object is decoded into
the Go type that serves its `apiVersion`/`kind` (e.g. `Deployment`, `Service`),
strictly. Two things are reported:

- **a field of the wrong type** — `replicas: "3"` where an integer is expected;
- **a field the API does not declare** — a typo, a renamed key, or a value put at
  the wrong level, such as `resources.memory` instead of
  `resources.limits.memory`. This is the same error server-side apply reports as
  "field not declared in schema", and each offending field is reported separately,
  by its full path.

The types come from the `k8s.io/api` version dmt is built against, so the check
follows whatever Kubernetes release that is. Nothing is downloaded and no schema
snapshot is embedded, so there is no catalog to regenerate and no way for the
check to drift from the API types the rest of dmt already uses.

**Custom resources are not checked.** Anything served by a
CustomResourceDefinition — the module's own CRDs included — has no registered Go
type and is skipped, as is any other unregistered kind. The rule reports
violations, never the absence of a type, so a skipped resource is simply silent.

**What it does not catch:** constraints that live in the OpenAPI schema rather
than in the Go type — a missing required field, a value outside an enum, a
`minimum`/`maxLength` bound. Those still surface at apply time.

Nor is the **content** of a binary field judged (`Secret.data`, `ConfigMap.binaryData`,
a webhook's `caBundle`). Such a field travels as base64, and dmt renders with values
generated from the module's openapi schema rather than the ones a cluster supplies:
a chart that passes a value straight through — expecting it to arrive already
encoded — would otherwise be reported for a payload dmt itself invented. The shape
around it is still checked, so a `data` that is not a map of strings still fails.

**Why it matters:**

Rendered templates frequently drift from the API they target: a value of the
wrong type, a renamed field, a key indented one level off. Such issues otherwise
surface only at `helm install` / apply time. Decoding against the real API types
during lint moves that feedback left.

Custom resources stay out of scope on purpose: the definition a cluster actually
serves is not knowable from a source tree, so the only available answers would
come from a third-party catalog that lags upstream or from a CRD that may not be
the one installed. A false finding against a stale schema costs more than the
check is worth.

**Configuration:**

```yaml
linters-settings:
  templates:
    rules:
      schema-validation:
        impact: error   # or warn / ignore
    exclude-rules:
      schema-validation:
        - kind: MyResource
          name: my-resource
```

**Which Kubernetes version is checked against:**

Whichever `k8s.io/api` is in `go.mod`. Bumping that dependency is the whole of
updating this rule — there is nothing else to regenerate.

---

### deprecated-httproute-annotations

**Purpose:** Flags annotation keys used to work around a missing native
HTTPRoute setting — an ALB-specific annotation standing in for a field
Gateway API's HTTPRoute now exposes directly — so authors migrate to the
native field instead of copying the annotation-based workaround into new
templates.

**Description:**

Scans all template files (`.yaml`, `.yml`, `.tpl`) for a small built-in list of
banned annotation keys and reports every occurrence, together with a concrete
workaround snippet for the replacement. Today the list has one entry:
`alb.network.deckhouse.io/response-headers-to-add`, deprecated in favor of the
native Gateway API `ResponseHeaderModifier` HTTPRoute filter.

**What it checks:**

1. Only runs when the module actually renders an `Ingress`, `HTTPRoute`, or
   `ListenerSet` — every banned annotation is specific to those resources, so a
   module with none of them is skipped entirely
2. All files in the `templates/` directory
3. Presence of a banned annotation key, as plain text — it does not matter
   whether the key appears as a YAML annotation or inside a Helm expression

**Why it matters:**

`alb.network.deckhouse.io/response-headers-to-add` predates Gateway API's own
`ResponseHeaderModifier` filter and applies to every rule of the HTTPRoute
object uniformly (there is no way to target one rule). The native filter is
per-rule, standards-based, and portable to any Gateway API implementation —
the annotation is a legacy-only escape hatch.

**Examples:**

❌ **Incorrect** - Setting the deprecated annotation:

```yaml
# templates/httproute.yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
  annotations:
    alb.network.deckhouse.io/response-headers-to-add: '{"Strict-Transport-Security":"max-age=31536000; includeSubDomains"}'
spec:
  rules:
    - backendRefs:
        - name: dashboard
          port: 443
```

**Error:**
```
Error: Annotation "alb.network.deckhouse.io/response-headers-to-add" must not be used: deprecated in favor of the native Gateway API HTTPRoute ResponseHeaderModifier filter. Add this filter to the relevant HTTPRoute rule instead:
  rules:
  - backendRefs: [...]
    matches: [...]
    filters:
    - type: ResponseHeaderModifier
      responseHeaderModifier:
        add:
        - name: Strict-Transport-Security
          value: max-age=31536000; includeSubDomains
```

✅ **Correct** - Using the native HTTPRoute filter:

```yaml
# templates/httproute.yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
spec:
  rules:
    - backendRefs:
        - name: dashboard
          port: 443
      filters:
        - type: ResponseHeaderModifier
          responseHeaderModifier:
            add:
              - name: Strict-Transport-Security
                value: max-age=31536000; includeSubDomains
```

**Configuration:**

The rule supports excluding specific files and directories (paths are relative
to the module root):

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      deprecated-httproute-annotations:
        files:
          - templates/legacy-ingress.yaml
        directories:
          - templates/vendor/
```

---

### documentation-links

**Purpose:** Makes documentation links in alerts and dashboards point to the
in-cluster documentation, so that they work in closed environments where the
public site is unreachable.

**Description:**

Scans alert and dashboard sources for links to `https://deckhouse.io/...` or
`https://deckhouse.ru/...` and reports every occurrence with its line number,
suggesting the `helm_lib_module_documentation_uri` helper from lib-helm. The
helper renders a link to the in-cluster documentation
(`<scheme>://documentation.<publicDomain>/<path>`) and falls back to
`https://deckhouse.io/<path>` when `publicDomainTemplate` is not set.

Findings are reported at the `warn` level by default.

**What it checks:**

1. `monitoring/prometheus-rules/**/*.{yaml,yml,tpl}`
2. `monitoring/grafana-dashboards/**/*.{json,tpl}`
3. Files in `templates/` declaring alerts or dashboards: `PrometheusRule`,
   `CustomPrometheusRules`, `GrafanaDashboardDefinition`, and the
   `*ObservabilityMetricsRulesGroup` and `*ObservabilityDashboard` resources of
   the observability module. Logs rules groups are not scanned: they hold
   recording rules only, without annotations
4. A link in a branch rendered only when the in-cluster documentation is
   unavailable is a valid fallback and is not reported. The documentation is
   unavailable when `.Values.global.modules.publicDomainTemplate` is not set or
   the `documentation` module is disabled. Files rendered by Helm are parsed
   with Go's `text/template/parse`, so the rule follows nested blocks and
   `else if`/`else with` chains, and in conditions `not`, `and`, `or`, `empty`,
   comparisons with `""` and parentheses:

   ```gotemplate
   {{ if .Values.global.modules.publicDomainTemplate }}...{{ else }}https://deckhouse.io/...{{ end }}
   {{ if has "documentation" .Values.global.enabledModules }}...{{ else }}https://deckhouse.io/...{{ end }}
   {{ if not .Values.global.modules.publicDomainTemplate }}https://deckhouse.io/...{{ end }}
   ```

   The else branch of a condition combined with an unrelated value, such as
   `{{ if and .Values.global.modules.publicDomainTemplate .Values.foo }}`, is not
   a fallback: it is also rendered when the documentation is available.
   Conditions on template variables (`{{ if $domain }}`) are not followed, and a
   file that does not parse has no fallbacks

Source files are scanned instead of rendered objects: lib-helm passes only
`.tpl` files from `monitoring/` through `tpl`, so plain `.yaml` rules and
`.json` dashboards never reach Helm templating. Such a file has to be renamed
to `.tpl` before it can use the helper, and the Prometheus/Grafana templates
already in it have to be escaped, e.g. ``{{`{{ $labels.node }}`}}``.

**Why it matters:**

Clusters in closed environments cannot reach the public documentation site,
while the in-cluster documentation serves the docs of every enabled module.

**Examples:**

❌ **Incorrect** - Linking to the public site:

```yaml
# monitoring/prometheus-rules/node.yaml
- name: node
  rules:
    - alert: NodeUnmanaged
      annotations:
        description: |
          The {{ $labels.node }} Node is not managed, see the [instructions](https://deckhouse.io/modules/node-manager/faq.html#how-to-clean-up-a-node-for-adding-to-the-cluster).
```

**Warning:**
```
Link "https://deckhouse.io/modules/node-manager/faq.html#how-to-clean-up-a-node-for-adding-to-the-cluster" points to the public documentation site, which is unreachable from closed environments. Link to the in-cluster documentation instead: {{ include "helm_lib_module_documentation_uri" (list . "/modules/node-manager/faq.html#how-to-clean-up-a-node-for-adding-to-the-cluster") }}. This file is not rendered by Helm: rename it to .tpl and escape the existing Prometheus/Grafana templates, e.g. {{`{{ $labels.node }}`}}
```

✅ **Correct** - Using the helper in a `.tpl` file:

```yaml
# monitoring/prometheus-rules/node.tpl
- name: node
  rules:
    - alert: NodeUnmanaged
      annotations:
        description: |
          The {{`{{ $labels.node }}`}} Node is not managed, see the [instructions]({{ include "helm_lib_module_documentation_uri" (list . "/modules/node-manager/faq.html#how-to-clean-up-a-node-for-adding-to-the-cluster") }}).
```

**Configuration:**

The rule supports excluding specific files and directories (paths are relative
to the module root):

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      documentation-links:
        files:
          - monitoring/prometheus-rules/legacy.yaml
        directories:
          - monitoring/grafana-dashboards/vendor/
```

---

### ingress-enablement

**Purpose:** Ensures an Ingress's creation can be turned off the same way every
other module's can: via `global.modules.ingress.enabled` or the module's own
`<module>.ingress.enabled` override.

**Description:**

Scans every template file that emits a `kind: Ingress` manifest and reports the
ones that never reference `helm_lib_module_ingress_enabled` — the shared
`helm_lib` helper that checks the module override first, then the global
setting, defaulting to enabled when neither is set — anywhere in the same
file.

**What it checks:**

1. Only runs when the module actually renders an `Ingress`: a module with none
   has nothing for this check to say
2. Every file in `templates/` whose rendered output would contain
   `kind: Ingress`
3. That the same file also references `helm_lib_module_ingress_enabled`

**This is a same-file, textual heuristic, not a template-scope analysis.** It
does not verify that the helper actually gates the specific manifest it
found — only that both the `kind: Ingress` line and the helper name appear
somewhere in the same file. In every module observed so far the guard and the
manifest it protects live in the same file (`{{- if eq (include
"helm_lib_module_ingress_enabled" .) "true" }}` wrapping the whole
document), so this catches the case that actually matters — an Ingress with no
enablement check at all — without needing a real Helm control-flow parser.

**Why it matters:**

An Ingress that never checks the shared helper renders unconditionally: it
cannot be disabled by an operator who sets `ingress.enabled: false` at either
the global or the module level, and every module is expected to honor that
knob the same way.

**Examples:**

❌ **Incorrect** - Ingress with no enablement check:

```yaml
# templates/ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  namespace: d8-my-module
spec:
  rules:
    - host: dashboard.example.com
```

**Error:**
```
Error: File creates a Ingress object but never checks "helm_lib_module_ingress_enabled", so its creation cannot be controlled via global.modules.ingress.enabled or myModule.ingress.enabled. Guard the manifest with {{- if eq (include "helm_lib_module_ingress_enabled" .) "true" }} ... {{- end }} (requires lib_helm v1.72.21+) so it can be disabled the same way every other module's Ingress does.
```

The exact `.Values` path named in the finding is computed from the module's own
name (`myModule` above is `my-module` converted to camelCase), so it always
matches what that module's own values.yaml actually calls it.

✅ **Correct** - Guarded by the shared helper:

```yaml
# templates/ingress.yaml
{{- if eq (include "helm_lib_module_ingress_enabled" .) "true" }}
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  namespace: d8-my-module
spec:
  rules:
    - host: dashboard.example.com
{{- end }}
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      ingress-enablement:
        files:
          - templates/ingress.yaml   # module has a documented reason to skip the helper
        directories:
          - templates/vendor/
```

---

### gateway-enablement

**Purpose:** The Gateway API counterpart of [ingress-enablement](#ingress-enablement):
ensures HTTPRoute and ListenerSet creation can be turned off via
`global.modules.gatewayAPI.enabled` or the module's own
`<module>.gatewayAPI.enabled` override.

**Description:**

Scans every template file that emits a `kind: HTTPRoute` or `kind:
ListenerSet` manifest and reports the ones that never reference
`helm_lib_module_gateway_enabled` — the shared helper that requires both an
enabled flag and a resolvable Gateway (module, then global, then
`global.discovery.gatewayAPIDefaultGateway`) — anywhere in the same file.

**What it checks:**

1. Only runs when the module actually renders an `HTTPRoute` or `ListenerSet`:
   a module with neither has nothing for this check to say
2. Every file in `templates/` whose rendered output would contain
   `kind: HTTPRoute` or `kind: ListenerSet`
3. That the same file also references `helm_lib_module_gateway_enabled`

Same same-file heuristic and trade-off as `ingress-enablement` — see that
rule's description for the reasoning.

**Why it matters:**

Unlike Ingress, Gateway API has no safe default: a module cannot assume a
Gateway exists the way it can assume an `nginx` IngressClass exists. A
HTTPRoute/ListenerSet pair that skips `helm_lib_module_gateway_enabled` will
either render with no usable parent Gateway, or fail to respect an operator's
explicit `gatewayAPI.enabled: false`.

**Examples:**

❌ **Incorrect** - HTTPRoute with no enablement check:

```yaml
# templates/httproute.yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
  namespace: d8-my-module
spec:
  hostnames:
    - dashboard.example.com
```

**Error:**
```
Error: File creates a Gateway API (HTTPRoute/ListenerSet) object but never checks "helm_lib_module_gateway_enabled", so its creation cannot be controlled via global.modules.gatewayAPI.enabled or myModule.gatewayAPI.enabled, with a Gateway resolvable via global.discovery.gatewayAPIDefaultGateway, global.modules.gatewayAPI.gateway, or myModule.gatewayAPI.gateway. Guard the manifest with {{- if eq (include "helm_lib_module_gateway_enabled" .) "true" }} ... {{- end }} (requires lib_helm v1.72.21+) so it can be disabled the same way every other module's Gateway API (HTTPRoute/ListenerSet) does.
```

As with `ingress-enablement`, the `.Values` paths named in the finding are
computed from the module's own name.

✅ **Correct** - Guarded by the shared helper:

```yaml
# templates/httproute.yaml
{{- $moduleGateway := dict }}
{{- include "helm_lib_module_gateway" (list . $moduleGateway) }}
{{- if and (eq (include "helm_lib_module_gateway_enabled" .) "true") .Values.global.modules.publicDomainTemplate }}
apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: dashboard
  namespace: d8-my-module
spec:
  parentRef:
    name: {{ $moduleGateway.name }}
    namespace: {{ $moduleGateway.namespace }}
  listeners:
    - name: http
      protocol: HTTP
      port: 80
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
  namespace: d8-my-module
spec:
  hostnames:
    - dashboard.example.com
{{- end }}
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      gateway-enablement:
        files:
          - templates/multicluster/api-proxy/httproute.yaml
        directories:
          - templates/vendor/
```

---

### https-certificate-reuse

> **Warning:** Requires modules to vendor `lib_helm` (`deckhouse_lib_helm`)
> **v1.72.21 or newer** — the two-prefix form of `helm_lib_module_https_secret_name`
> was only added in that release.

**Purpose:** Ensures a module that serves the same certificate over both
Ingress and Gateway API copies its `CustomCertificate`-mode certificate
exactly once, and that both flows reuse that one copy via
`helm_lib_module_https_secret_name` — Ingress with the plain, one-prefix
form, HTTPRoute/ListenerSet with the two-prefix form, linking back to the
exact same base prefix.

**Description:**

`helm_lib_module_https_secret_name` has an optional third argument:
`{{ include "helm_lib_module_https_secret_name" (list . "base-prefix" "gateway-prefix") }}`.
In `CertManager` mode it resolves to `gateway-prefix`'s own secret — Gateway
API needs its own `cert-manager` `Certificate`, validated through a separate
`ClusterIssuer`. In `CustomCertificate` mode it ignores the override and
resolves to `base-prefix`'s secret instead, since custom certificate data is
the same regardless of which resource consumes it. That is the entire point
of the two-prefix form: a module using it never needs a second
`CustomCertificate` copy for its Gateway API flow.

This rule scans every template file for `helm_lib_module_https_copy_custom_certificate`
calls (which actually create a `CustomCertificate`-mode `Secret`) and for
`helm_lib_module_https_secret_name` calls, classifying each
`helm_lib_module_https_secret_name` call by the kind(s) declared in its own
YAML document — a file is split on `---` separators first, since one file
commonly bundles a `HTTPRoute`/`ListenerSet` alongside the cert-manager
`Certificate` that feeds it. A call inside a `kind: Certificate` document is
excluded entirely: a `Certificate`'s own `secretName` always uses the plain
form to declare a new target secret for cert-manager to populate, which
isn't a manifest "reusing" a shared secret. Otherwise a call counts as an
`Ingress` or Gateway API reference if its own document declares `kind:
Ingress` or `kind: HTTPRoute`/`kind: ListenerSet` respectively. It reports,
deduplicated by location:

1. A secret prefix copied by more than one
   `helm_lib_module_https_copy_custom_certificate` call
2. An `Ingress`-file reference using the two-prefix form — Ingress never
   needs a Gateway-API-specific override
3. A `HTTPRoute`/`ListenerSet`-file reference using the plain one-prefix
   form — without the override argument, that manifest names its own,
   independent secret instead of reusing the Ingress flow's
4. A two-prefix form's override prefix that is *also* independently copied
5. Two copied prefixes follow the `<stem>-ingress-tls` / `<stem>-httproute-tls`
   naming convention for the same stem (e.g. `istio-ingress-tls` and
   `istio-httproute-tls`) — unlike checks 1-4, this one fires purely from the
   `helm_lib_module_https_copy_custom_certificate` calls themselves, so it
   also catches a module that copies both variants but hasn't wired up (or
   has wired up incorrectly) either flow's reference to
   `helm_lib_module_https_secret_name` at all. It runs last and only adds a
   finding at a location none of checks 1-4 already reported.

**What it checks:**

1. Only runs when the module renders both an `Ingress` and a
   `HTTPRoute`/`ListenerSet`: reuse across flows is only possible when both
   exist
2. Every file in `templates/` for calls to
   `helm_lib_module_https_copy_custom_certificate` and
   `helm_lib_module_https_secret_name`
3. Whether the five conditions above hold, as described

**This is a textual, whole-module heuristic**, not a value-flow analysis: it
only recognizes prefixes passed as string literals, and classifies a
`helm_lib_module_https_secret_name` call by the resource kind(s) declared in
its own `---`-delimited document (not by full YAML parsing, so a document
with more than one `kind:` line, however unusual, is classified by whichever
kinds match). A module that legitimately copies more than one certificate for
unrelated services — each with its own prefix, referenced consistently by
that service's own Ingress and Gateway API manifests — is not flagged by
checks 1-4, since those are scoped to whether a given prefix's *own*
consumers use it correctly, not to how many distinct prefixes exist in the
module. The rule deliberately does not check that a `HTTPRoute`/`ListenerSet`
link's base prefix is also referenced by some `Ingress` file in the module:
that produced false positives when a module's Ingress and Gateway API
manifests for the same certificate live in separate directories the rule
doesn't otherwise correlate. Check 5 is a narrower exception: it relies on
the `<stem>-ingress-tls` / `<stem>-httproute-tls` naming convention rather
than any reference, so a module that names two genuinely unrelated
certificates with that same convention (e.g. `auth-ingress-tls` and
`auth-httproute-tls` for two unrelated purposes) would be a false positive in
principle — in practice this convention is used consistently for the paired
case throughout the module ecosystem.

**Why it matters:**

A module that copies the same custom certificate data under two prefixes
ships an extra `Secret` that serves no purpose: the Gateway API flow already
gets the base prefix's certificate in `CustomCertificate` mode through the
two-prefix form, and the override prefix only matters in `CertManager` mode,
where it names a `cert-manager` `Certificate`'s target secret — not a
`CustomCertificate` copy. A Gateway API manifest that uses the plain form
instead of linking back to the Ingress flow's secret gets its own
independent secret in every mode, including `CustomCertificate`, which is
either a second wasteful copy or — if no matching copy exists at all under
that name — a broken reference.

**Examples:**

❌ **Incorrect** - copying the certificate once per flow, and referencing
the Gateway-API-only copy with the plain form instead of linking back to the
Ingress flow's secret:

```yaml
# templates/custom-certificate.yaml
{{- include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "my-module-ingress-tls") }}
{{- include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "my-module-httproute-tls") }}
```

```yaml
# templates/httproute.yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
spec:
  tls:
    secretRef:
      name: {{ include "helm_lib_module_https_secret_name" (list . "my-module-httproute-tls") }}
```

**Error:**
```
Error: HTTPRoute/ListenerSet references its TLS secret with the plain form of helm_lib_module_https_secret_name (list . "my-module-httproute-tls"). It is recommended to use the extended form instead (list . "<ingress-secret-prefix>" "my-module-httproute-tls"), which allows reusing the custom certificate secret in case CustomCertificate mode is enabled.
```

Copying the override prefix as well (rather than fixing the reference) is
flagged too, once the reference is corrected to link back to it:

```
Error: File copies a custom certificate under secret prefix "my-module-httproute-tls", but "my-module-httproute-tls" is only meant to be the Gateway-API-specific override in the two-prefix form of helm_lib_module_https_secret_name (list . "my-module-ingress-tls" "my-module-httproute-tls"), found in templates/httproute.yaml:8. Under CustomCertificate mode both the Ingress and Gateway API flows already resolve to "my-module-ingress-tls"'s copy, so copying one under "my-module-httproute-tls" too is a duplicate — remove this helm_lib_module_https_copy_custom_certificate call and let the two-prefix form share "my-module-ingress-tls"'s certificate.
```

❌ **Incorrect** (check 5) - both copies exist, but neither flow's manifest
references `helm_lib_module_https_secret_name` at all yet (or does so
incorrectly elsewhere) — this is caught from the copy calls alone:

```yaml
# templates/custom-certificate.yaml
{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "istio-ingress-tls") }}
{{ $moduleGateway := dict }}
{{ include "helm_lib_module_gateway" (list . $moduleGateway) }}
{{ if $moduleGateway }}
{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "istio-httproute-tls") }}
{{ end }}
```

**Error:**
```
Error: File copies a custom certificate under secret prefix "istio-httproute-tls", which by naming convention is the Gateway API/HTTPRoute variant of "istio-ingress-tls" — also copied via helm_lib_module_https_copy_custom_certificate, in templates/custom-certificate.yaml:1. Copy the certificate once, under "istio-ingress-tls", and reference it from the Gateway API flow with the two-prefix form of helm_lib_module_https_secret_name (list . "istio-ingress-tls" "istio-httproute-tls") instead of copying it separately.
```

✅ **Correct** - copying the certificate once and sharing it:

```yaml
# templates/custom-certificate.yaml
{{- include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "my-module-ingress-tls") }}
```

```yaml
# templates/httproute.yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
spec:
  tls:
    secretRef:
      name: {{ include "helm_lib_module_https_secret_name" (list . "my-module-ingress-tls" "my-module-httproute-tls") }}
```

**Configuration:**

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      https-certificate-reuse:
        files:
          - templates/legacy-certificate.yaml
        directories:
          - templates/vendor/
```

### listenerset-redirect

**Purpose:** Ensures that every hostname a `ListenerSet` exposes over HTTPS also has a plain-HTTP (port 80) listener, so a client that arrives over plain HTTP can be redirected to HTTPS instead of being refused. The port 80 listener itself must then be wired to a redirect — see [httproute-redirect](#httproute-redirect).

**What it checks:**

For every `ListenerSet` rendered by the module, each hostname that has at least one `HTTPS` listener must also have an `HTTP` listener on port `80` for the same hostname.

**Why this matters:**

- Without the port 80 listener, plain HTTP requests to an HTTPS-only host get a connection refused / no listener error rather than a redirect to HTTPS.
- It keeps the redirect topology uniform across every public host the module exposes.

❌ **Incorrect** — an HTTPS host with no HTTP (port 80) listener:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: istio
spec:
  listeners:
  - name: istio-metadata
    hostname: metadata.example.com
    port: 443
    protocol: HTTPS
    # ❌ no port 80 HTTP listener for metadata.example.com
```

```text
Error: ListenerSet "istio" exposes host "metadata.example.com" over HTTPS but has no HTTP (port 80) listener for the same host
```

✅ **Correct** — every HTTPS host also has a port 80 listener:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: istio
spec:
  listeners:
  - name: istio
    hostname: grafana.example.com
    port: 443
    protocol: HTTPS
    tls:
      mode: Terminate
      certificateRefs:
      - kind: Secret
        name: istio-ingress-tls
  - name: istio-redirect
    hostname: grafana.example.com
    port: 80
    protocol: HTTP
```

**Configuration:**

Exclusions are keyed by **listener section name**, not hostname — hostnames are
rendered from `publicDomainTemplate` and are not known in advance, while section
names are stable literals in the template. A single HTTPS-only section (e.g. a
machine-to-machine metadata endpoint) can be exempted without silencing the rule
for the other sections of the same ListenerSet. `name` (the ListenerSet name) and
`section` are both optional wildcards — omit `name` to match the section in any
ListenerSet.

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      listenerset-redirect:
        - name: istio                # ListenerSet name (optional; omit to match any)
          section: istio-metadata    # HTTPS-only listener section that needs no HTTP redirect listener
```

### httproute-redirect

**Purpose:** Ensures that every plain-HTTP (port 80) redirect section of a `ListenerSet` — one whose hostname is also served over HTTPS — is backed by an `HTTPRoute` that redirects it to HTTPS. It complements [listenerset-redirect](#listenerset-redirect): that rule guarantees the port 80 listener exists, this one guarantees something actually redirects it.

**What it checks:**

For every `ListenerSet` HTTP (port 80) listener whose hostname is also served over HTTPS (a redirect section), there must be an `HTTPRoute` that:

1. has a `spec.parentRefs` entry targeting that `ListenerSet` and its `sectionName`, and
2. has a rule with a `RequestRedirect` filter to HTTPS (`scheme: https`, or `port: 443`).

Hostnames served over plain HTTP only are not redirect sections and need no redirecting HTTPRoute.

❌ **Incorrect** — a redirect section with no HTTPRoute redirecting it:

```yaml
# ListenerSet has an "istio-redirect" port 80 section for an HTTPS host,
# but no HTTPRoute targets sectionName: istio-redirect with a RequestRedirect filter.
```

```text
Error: ListenerSet "istio" section "istio-redirect" is an HTTP (port 80) redirect listener for host "grafana.example.com", but no HTTPRoute redirects it to HTTPS
```

✅ **Correct** — an HTTPRoute redirects the section to HTTPS:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: kiali-redirect
spec:
  parentRefs:
  - group: gateway.networking.k8s.io
    kind: ListenerSet
    name: istio
    sectionName: istio-redirect  # ✅ the port 80 redirect section
  rules:
  - filters:
    - type: RequestRedirect
      requestRedirect:
        scheme: https      # ✅ redirect to HTTPS
        statusCode: 301
```

**Configuration:**

Exclusions are per-section, so one redirect section can be exempted without
silencing the rule for the other sections of the same ListenerSet. `name` (the
ListenerSet name) and `section` are both optional wildcards.

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      httproute-redirect:
        - name: istio                 # ListenerSet name (optional; omit to match any)
          section: istio-redirect     # redirect section intentionally left without a redirecting HTTPRoute
```

---

### vpa-resources-condition

**Purpose:** Keeps container `resources` independent of VPA, so a pod always
starts with its requests and limits.

**Description:**

Scans the raw template sources (`.yaml`, `.yml`, `.tpl` under `templates/`):
after rendering the condition is gone, and a container without requests looks
the same as one that never had them. Inside a container `resources:` block —
including `requests:`, `limits:` and single values — every `if` / `else if`
whose condition checks VPA is reported:

- `.Values.global.enabledModules | has "vertical-pod-autoscaler"` (and `-crd`)
- `.Capabilities.APIVersions.Has "autoscaling.k8s.io/..."`

The same check guarding the `VerticalPodAutoscaler` object itself is fine. A
`resources:` holding a list (an RBAC rule's resource names) is not container
resources and is skipped.

**Why it matters:**

The VPA admission webhook overwrites requests on pod creation whatever the
template says, so the condition gains nothing. It costs a lot: until VPA has a
recommendation (new cluster, first enable of the module, new component) or when
the webhook is unavailable (`failurePolicy: Ignore`), the container gets no
requests, and a pod with no requests and limits is `BestEffort` until it is
recreated. The rule dates from 2020, when a linter forbade requests next to
VPA; that ban was dropped in deckhouse#3919.

**Examples:**

❌ **Incorrect** — requests depend on VPA:

```yaml
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_only_logs" . | nindent 12 }}
{{- if not (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
            {{- include "webhook_resources" . | nindent 12 }}
{{- end }}
```

```text
Warning: Container resources must not depend on VPA: render requests and limits unconditionally. VPA overrides them through its admission webhook anyway, while without them the pod starts as BestEffort until VPA has a recommendation
```

✅ **Correct** — requests are always rendered:

```yaml
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_only_logs" . | nindent 12 }}
            {{- include "webhook_resources" . | nindent 12 }}
```

**Configuration:**

The rule reports warnings by default; raise it with a per-rule impact. Files and
directories (relative to the module root) can be excluded:

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      vpa-resources-condition:
        files:
          - templates/legacy/deployment.yaml
        directories:
          - templates/vendor/
```

---

### grantable-definition-name

**Purpose:** Keeps the name of a `GrantableClusterResourceDefinition`
(`multitenancy.deckhouse.io/v1alpha1`) equal to the resource it grants, the way
a CRD is named after its plural.

**Description:**

Checks every rendered `GrantableClusterResourceDefinition` of the module.
`metadata.name` must be the plural of `spec.grantedResource` (`apiGroup` +
`kind`), or `<plural>.<apiGroup>` — the CRD naming — only when the plural alone
collides with a resource of another group or a built-in Kubernetes resource.
The plural is taken from:

1. a built-in table of cluster-scoped resources: `StorageClass`,
   `PriorityClass`, `RuntimeClass`, `IngressClass`, `ClusterRole`,
   `VolumeSnapshotClass` (`snapshot.storage.k8s.io`), `Namespace`, `Node`,
   `PersistentVolume`, `CSIDriver`, `GatewayClass` and the other cluster-scoped
   kinds of Kubernetes;
2. a CRD of the same module: the files under `crds/` (at any depth, except
   `doc-ru-*`) and the CRDs among the rendered objects, matched by group and kind.

Which form is valid depends on where the kind comes from:

| Granted kind | Valid names |
|---|---|
| built-in (from the table, including the core group) | `<plural>` only: the built-in resource owns its plural |
| CRD of the module whose plural is also the plural of a built-in resource (`ingressclasses.example.deckhouse.io`) | `<plural>.<apiGroup>` only |
| any other CRD of the module | `<plural>` or `<plural>.<apiGroup>`: dmt does not see other modules, so a qualified name for a collision with another module's resource is accepted |

A kind found in neither — a CRD of another module — is reported as a warning
saying the name cannot be verified. A value-backed definition (no
`spec.grantedResource` or an empty `kind`) has no resource to be named after:
its name has to be lowercase kebab-case of at most 63 characters and must not
be the plural of a built-in resource or of a CRD of the module, or it would read
as that resource.

Templates usually gate the definition on
`.Capabilities.APIVersions.Has "multitenancy.deckhouse.io/v1alpha1/GrantableClusterResourceDefinition"`;
dmt renders with that API version (and `GrantableClusterResourceReference`)
available. A definition gated on `.Values.global.enabledModules | has
"multitenancy-manager"` renders only if the global values list that module.

**Why it matters:**

ClusterResourceGrantPolicy, AvailableClusterResource and the
GrantableClusterResourceReferences address a definition by its name. A name
that differs from the resource makes it read as a different resource, and two
modules naming definitions after their own taste collide.

**Examples:**

❌ **Incorrect:**

```yaml
apiVersion: multitenancy.deckhouse.io/v1alpha1
kind: GrantableClusterResourceDefinition
metadata:
  name: priority-classes
spec:
  grantedResource:
    apiGroup: scheduling.k8s.io
    kind: PriorityClass
```

```text
Warning: Module "my-module": GrantableClusterResourceDefinition "priority-classes" must be named "priorityclasses": scheduling.k8s.io/PriorityClass is a built-in resource, its plural is unambiguous and takes no group suffix
```

✅ **Correct:**

```yaml
apiVersion: multitenancy.deckhouse.io/v1alpha1
kind: GrantableClusterResourceDefinition
metadata:
  name: priorityclasses
spec:
  grantedResource:
    apiGroup: scheduling.k8s.io
    kind: PriorityClass
```

**Configuration:**

The rule reports warnings by default; raise it with a per-rule impact. Definitions
can be excluded by name:

```yaml
# .dmtlint.yaml
linters-settings:
  templates:
    exclude-rules:
      grantable-definition-name:
        - legacy-definition-name
```
