package proto

// FeatureExecutionPools announces cross-machine Execution Pools, Device Topology, and pool-routed POST /api/v1/sessions.
const FeatureExecutionPools = "execution_pools"

// FeatureEntityLinks announces peer ResourceEntity nodes and arbitrary EntityLinks across Sessions and Resources.
const FeatureEntityLinks = "entity_links"

func init() {
	Features = append(Features, FeatureExecutionPools, FeatureEntityLinks)
}
