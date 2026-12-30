package mcpserver

import "github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"

// setOrderDetails writes the order confidence, the uncertain pair count, and
// the bounded uncertain order references of a bundle from its items.
func setOrderDetails(bundle *evidence.Bundle) {
	bundle.OrderConfidence, bundle.ApproximateOrderPairs, bundle.UncertainOrderRefs, bundle.UncertainOrderRefsTruncated =
		evidence.OrderDetails(bundle.Items)
}

// setOrderDetailsBy is setOrderDetails for a timeline in which several reads
// can have the same source kind. The origin function states the read and the
// clock of each item.
func setOrderDetailsBy(bundle *evidence.Bundle, origin func(evidence.Item) evidence.OrderOrigin) {
	bundle.OrderConfidence, bundle.ApproximateOrderPairs, bundle.UncertainOrderRefs, bundle.UncertainOrderRefsTruncated =
		evidence.OrderDetailsBy(bundle.Items, origin, evidence.MaxUncertainOrderRefs)
}

// setServiceStatusOrderDetails writes the order confidence, the uncertain pair
// count, and the bounded uncertain order references of a service status
// response from its items.
func setServiceStatusOrderDetails(out *ServiceStatusOut) {
	out.OrderConfidence, out.ApproximateOrderPairs, out.UncertainOrderRefs, out.UncertainOrderRefsTruncated =
		evidence.OrderDetails(out.Items)
}
