package composegraph

import (
	"cmp"
	"slices"
)

// Resource kinds with their own graph handling.
const (
	kindConfigMap = "ConfigMap"
	kindSecret    = "Secret"
	kindService   = "Service"
	kindIngress   = "Ingress"
)

// isWorkload reports whether kind is a Pod-template-bearing workload
// (selector matching, probes, ConfigMap/Secret refs all read from the same
// spec.template shape).
func isWorkload(kind string) bool {
	switch kind {
	case "Deployment", "StatefulSet", "DaemonSet":
		return true
	default:
		return false
	}
}

// isGraphable reports whether kind becomes a node. RBAC, Namespace, and
// similar scaffolding kinds are parsed (for ownerReference resolution) but
// never drawn. ReplicaSet/Pod/Job aren't workloads — they don't get
// selector/probe/ConfigMap-ref edges — but they're the kinds that actually
// carry ownerReferences in a `kubectl get all -o yaml` dump, so they're
// graphable to make the ownership chain (Deployment → ReplicaSet → Pod)
// visible.
func isGraphable(kind string) bool {
	switch kind {
	case "ReplicaSet", "Pod", "Job", kindService, kindIngress, kindConfigMap, kindSecret:
		return true
	default:
		return isWorkload(kind)
	}
}

// k8sGraph accumulates the graph while buildK8sGraph adds each kind of edge.
type k8sGraph struct {
	g         *Graph
	nodes     []k8sResource          // graphable resources, sorted
	byKey     map[string]k8sResource // every resource, by resourceKey
	services  []k8sResource
	workloads []k8sResource
}

// buildK8sGraph converts decoded Kubernetes resources into a [Graph]:
// nodes are workloads/Services/Ingresses/ConfigMaps/Secrets; edges come
// from ownerReferences, Service selector → workload label matching, and
// Ingress backend → Service name matching, and workload → ConfigMap/Secret
// env/volume references. Resources sharing a namespace are grouped into a
// subgraph if any resource declares one explicitly.
func buildK8sGraph(resources []k8sResource) *Graph {
	slices.SortFunc(resources, func(a, b k8sResource) int {
		return cmp.Or(
			cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Name, b.Name),
		)
	})

	k := &k8sGraph{g: &Graph{}, byKey: map[string]k8sResource{}}
	grouped := false
	for _, r := range resources {
		grouped = grouped || r.Namespace != ""
		k.byKey[resourceKey(r)] = r
		if isGraphable(r.Kind) {
			k.nodes = append(k.nodes, r)
		}
	}
	k.services = filterKind(k.nodes, kindService)
	k.workloads = filterWorkloads(k.nodes)

	for _, r := range k.nodes {
		node := Node{Key: resourceKey(r), Name: r.Name, Shape: shapeFor(r)}
		if grouped {
			node.Group = namespaceOrDefault(r.Namespace)
		}
		k.g.Nodes = append(k.g.Nodes, node)
	}
	k.addOwnerEdges()
	k.addServiceEdges()
	k.addIngressEdges()
	k.addConfigEdges()
	return k.g
}

func (k *k8sGraph) edge(from, to k8sResource, label string) {
	k.g.Edges = append(k.g.Edges, Edge{From: resourceKey(from), To: resourceKey(to), Label: label})
}

// addOwnerEdges draws owner → owned for each ownerReference whose owner is
// also drawn.
func (k *k8sGraph) addOwnerEdges() {
	for _, r := range k.nodes {
		for _, ref := range r.OwnerRefs {
			ownerKey := namespaceOrDefault(r.Namespace) + "/" + ref.Kind + "/" + ref.Name
			if owner, ok := k.byKey[ownerKey]; ok && isGraphable(owner.Kind) {
				k.edge(owner, r, "")
			}
		}
	}
}

// addServiceEdges draws Service → workload where the selector matches the
// workload's pod template labels.
func (k *k8sGraph) addServiceEdges() {
	for _, svc := range k.services {
		selector := getStringMapPath(svc.Raw, "spec", "selector")
		if len(selector) == 0 {
			continue
		}
		for _, w := range k.workloads {
			labels := getStringMapPath(w.Raw, "spec", "template", "metadata", "labels")
			if w.Namespace == svc.Namespace && labelsMatch(selector, labels) {
				k.edge(svc, w, "")
			}
		}
	}
}

// addIngressEdges draws Ingress → Service for each backend, labelled with
// the path.
func (k *k8sGraph) addIngressEdges() {
	for _, ing := range filterKind(k.nodes, kindIngress) {
		for _, backend := range ingressBackends(ing.Raw) {
			for _, svc := range k.services {
				if svc.Namespace == ing.Namespace && svc.Name == backend.serviceName {
					k.edge(ing, svc, backend.path)
				}
			}
		}
	}
}

// addConfigEdges draws workload → ConfigMap/Secret for each reference.
func (k *k8sGraph) addConfigEdges() {
	configs := slices.Concat(filterKind(k.nodes, kindConfigMap), filterKind(k.nodes, kindSecret))
	for _, w := range k.workloads {
		for _, ref := range configMapAndSecretRefs(w.Raw) {
			for _, cs := range configs {
				if cs.Namespace == w.Namespace && cs.Kind == ref.kind && cs.Name == ref.name {
					k.edge(w, cs, "env")
				}
			}
		}
	}
}

func shapeFor(r k8sResource) string {
	switch r.Kind {
	case kindService:
		return shapeRounded
	case kindIngress:
		return shapeHexagon
	case kindConfigMap, kindSecret:
		return shapeCylinder
	default:
		if isWorkload(r.Kind) && hasProbe(r.Raw) {
			return shapeStadium
		}
		return ""
	}
}

func filterKind(resources []k8sResource, kind string) []k8sResource {
	var out []k8sResource
	for _, r := range resources {
		if r.Kind == kind {
			out = append(out, r)
		}
	}
	return out
}

func filterWorkloads(resources []k8sResource) []k8sResource {
	var out []k8sResource
	for _, r := range resources {
		if isWorkload(r.Kind) {
			out = append(out, r)
		}
	}
	return out
}

// labelsMatch reports whether every key/value in selector is present in
// labels (a Kubernetes label selector is a conjunction of equality
// matches for this practical subset — matchExpressions are not handled).
func labelsMatch(selector, labels map[string]string) bool {
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func hasProbe(spec map[string]any) bool {
	for _, c := range asMaps(getSlicePath(spec, "spec", "template", "spec", "containers")) {
		if _, ok := c["readinessProbe"]; ok {
			return true
		}
		if _, ok := c["livenessProbe"]; ok {
			return true
		}
	}
	return false
}

type ingressBackend struct {
	serviceName, path string
}

// ingressBackends reads spec.rules[].http.paths[].backend, supporting
// both the current networking.k8s.io/v1 shape (backend.service.name) and
// the legacy extensions/v1beta1 shape (backend.serviceName).
func ingressBackends(ing map[string]any) []ingressBackend {
	var out []ingressBackend
	for _, rule := range asMaps(getSlicePath(ing, "spec", "rules")) {
		for _, p := range asMaps(getSlicePath(rule, "http", "paths")) {
			path, _ := p["path"].(string)
			if name, ok := getStringPath(p, "backend", "service", "name"); ok {
				out = append(out, ingressBackend{serviceName: name, path: path})
				continue
			}
			if name, ok := getStringPath(p, "backend", "serviceName"); ok {
				out = append(out, ingressBackend{serviceName: name, path: path})
			}
		}
	}
	return out
}

type configRef struct {
	kind, name string
}

// refPath is where one kind of ConfigMap/Secret reference lives inside an
// envFrom entry, env entry or volume.
type refPath struct {
	kind string
	path []string
}

// nameKey is the field that holds a referenced ConfigMap or Secret name.
const nameKey = "name"

// configMapAndSecretRefs reads every ConfigMap/Secret a workload's pod
// template references: envFrom, env[].valueFrom, and volumes.
func configMapAndSecretRefs(workload map[string]any) []configRef {
	envFrom := []refPath{{kindConfigMap, []string{"configMapRef", nameKey}}, {kindSecret, []string{"secretRef", nameKey}}}
	env := []refPath{{kindConfigMap, []string{"valueFrom", "configMapKeyRef", nameKey}}, {kindSecret, []string{"valueFrom", "secretKeyRef", nameKey}}}
	volume := []refPath{{kindConfigMap, []string{"configMap", nameKey}}, {kindSecret, []string{"secret", "secretName"}}}

	var refs []configRef
	for _, c := range asMaps(getSlicePath(workload, "spec", "template", "spec", "containers")) {
		refs = appendRefs(refs, asMaps(toSlice(c["envFrom"])), envFrom)
		refs = appendRefs(refs, asMaps(toSlice(c["env"])), env)
	}
	return appendRefs(refs, asMaps(getSlicePath(workload, "spec", "template", "spec", "volumes")), volume)
}

// appendRefs appends, for each item, every reference that paths find in it,
// in the order of paths.
func appendRefs(refs []configRef, items []map[string]any, paths []refPath) []configRef {
	for _, item := range items {
		for _, rp := range paths {
			if name, ok := getStringPath(item, rp.path...); ok {
				refs = append(refs, configRef{kind: rp.kind, name: name})
			}
		}
	}
	return refs
}

func toSlice(v any) []any {
	s, _ := v.([]any)
	return s
}
