package mcpserver

import (
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// This file holds the versioned attribute schema of every source kind. Each
// constructor gives the contract of one kind, keyed by evidence kind. The
// rules name every attribute key that the adapter can emit, with the value
// shape and the provenance of the value. An attribute that an adapter adds
// later must be added here in the same change, or the allowlist omits it and
// counts the omission in Item.AttributesOmitted.
//
// upstream marks a value whose content the upstream response supplies,
// including a word that the adapter maps to a closed vocabulary. derived
// marks a value that the server computes from configuration, counters, or its
// own markers. The text redaction engine stays a separate defense layer for
// the values that pass.

func upstream(shape evidence.AttrShape) evidence.AttrRule {
	return evidence.AttrRule{Shape: shape, Upstream: true}
}

func derived(shape evidence.AttrShape) evidence.AttrRule {
	return evidence.AttrRule{Shape: shape}
}

func attrSchema(rules map[string]evidence.AttrRule) evidence.AttributeSchema {
	return evidence.AttributeSchema{Version: evidence.AttributeSchemaVersion, Rules: rules}
}

func gatusAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindEndpointCheck: attrSchema(map[string]evidence.AttrRule{
			"endpoint_key":            upstream(evidence.ShapeString),
			"name":                    upstream(evidence.ShapeString),
			"group":                   upstream(evidence.ShapeString),
			"found":                   derived(evidence.ShapeBool),
			"results":                 derived(evidence.ShapeNumber),
			"success_known":           derived(evidence.ShapeBool),
			"source_time_known":       derived(evidence.ShapeBool),
			"success":                 upstream(evidence.ShapeBool),
			"http_status":             upstream(evidence.ShapeNumber),
			"collection_time_derived": derived(evidence.ShapeBool),
			"source_zone_known":       derived(evidence.ShapeBool),
			"duration":                upstream(evidence.ShapeString),
			"errors":                  upstream(evidence.ShapeStringList),
		}),
	}
}

func dockerAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindContainer: attrSchema(map[string]evidence.AttrRule{
			"container_name":   upstream(evidence.ShapeString),
			"names":            upstream(evidence.ShapeStringList),
			"state":            upstream(evidence.ShapeString),
			"status":           upstream(evidence.ShapeString),
			"image":            upstream(evidence.ShapeString),
			"found":            derived(evidence.ShapeBool),
			"snapshot":         derived(evidence.ShapeBool),
			"health":           upstream(evidence.ShapeString),
			"health_readiness": derived(evidence.ShapeString),
			"compose_service":  upstream(evidence.ShapeString),
			"compose_project":  upstream(evidence.ShapeString),
			"created_at":       upstream(evidence.ShapeString),
		}),
	}
}

func lokiAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindLogLine: attrSchema(map[string]evidence.AttrRule{
			"line":            upstream(evidence.ShapeString),
			"severity_source": derived(evidence.ShapeString),
			"label_":          {Shape: evidence.ShapeString, Upstream: true, Prefix: true},
		}),
	}
}

func healthchecksAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindCronCheck: attrSchema(map[string]evidence.AttrRule{
			"name":                upstream(evidence.ShapeString),
			"slug":                upstream(evidence.ShapeString),
			"transition":          upstream(evidence.ShapeString),
			"current":             derived(evidence.ShapeBool),
			"status":              upstream(evidence.ShapeString),
			"grace":               upstream(evidence.ShapeNumber),
			"identity_unverified": derived(evidence.ShapeBool),
			"tags":                upstream(evidence.ShapeStringList),
			"last_ping":           upstream(evidence.ShapeString),
			"next_ping":           upstream(evidence.ShapeString),
		}),
	}
}

func beszelAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindMetricSample: attrSchema(map[string]evidence.AttrRule{
			"system_name":           upstream(evidence.ShapeString),
			"status":                upstream(evidence.ShapeString),
			"found":                 derived(evidence.ShapeBool),
			"snapshot":              derived(evidence.ShapeBool),
			"cpu_percent":           upstream(evidence.ShapeNumber),
			"cpu_source":            derived(evidence.ShapeString),
			"cpu":                   upstream(evidence.ShapeNumber),
			"cpu_invalid":           derived(evidence.ShapeBool),
			"cpu_legacy":            upstream(evidence.ShapeNumber),
			"cpu_unit":              derived(evidence.ShapeString),
			"memory_percent":        upstream(evidence.ShapeNumber),
			"memory_source":         derived(evidence.ShapeString),
			"mem":                   upstream(evidence.ShapeNumber),
			"memory_invalid":        derived(evidence.ShapeBool),
			"memory_legacy":         upstream(evidence.ShapeNumber),
			"memory_unit":           derived(evidence.ShapeString),
			"pages":                 derived(evidence.ShapeNumber),
			"mixed_page_age":        derived(evidence.ShapeBool),
			"pagination_overlap":    derived(evidence.ShapeBool),
			"pagination_unverified": derived(evidence.ShapeBool),
		}),
	}
}

func ntfyAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindNotification: attrSchema(map[string]evidence.AttrRule{
			"topic":          upstream(evidence.ShapeString),
			"priority":       upstream(evidence.ShapeNumber),
			"message":        upstream(evidence.ShapeString),
			"priority_valid": derived(evidence.ShapeBool),
			"tags":           upstream(evidence.ShapeStringList),
		}),
	}
}

func gotifyAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindNotification: attrSchema(map[string]evidence.AttrRule{
			"application_id":    derived(evidence.ShapeNumber),
			"source_time_known": derived(evidence.ShapeBool),
			"source_zone_known": derived(evidence.ShapeBool),
			"priority":          upstream(evidence.ShapeNumber),
			"priority_valid":    derived(evidence.ShapeBool),
			"title":             upstream(evidence.ShapeString),
			"message":           upstream(evidence.ShapeString),
		}),
	}
}

func prometheusAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindMetricSample: attrSchema(map[string]evidence.AttrRule{
			"result_type":       upstream(evidence.ShapeString),
			"value":             upstream(evidence.ShapeString),
			"value_state":       derived(evidence.ShapeString),
			"time_basis":        derived(evidence.ShapeString),
			"source_time_known": derived(evidence.ShapeBool),
			"source_zone_known": derived(evidence.ShapeBool),
			"metric":            upstream(evidence.ShapeString),
			"labels_dropped":    derived(evidence.ShapeNumber),
			"warning_below":     derived(evidence.ShapeNumber),
			"labels":            upstream(evidence.ShapeStringMap),
		}),
		evidence.KindAlertState: attrSchema(map[string]evidence.AttrRule{
			"object":            derived(evidence.ShapeString),
			"state":             upstream(evidence.ShapeString),
			"type":              derived(evidence.ShapeString),
			"source_time_known": derived(evidence.ShapeBool),
			"source_zone_known": derived(evidence.ShapeBool),
			"name":              upstream(evidence.ShapeString),
			"labels":            upstream(evidence.ShapeStringMap),
			"value":             upstream(evidence.ShapeString),
			"value_state":       derived(evidence.ShapeString),
		}),
	}
}

func alertmanagerAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindAlertState: attrSchema(map[string]evidence.AttrRule{
			"state":                  upstream(evidence.ShapeString),
			"source_time_known":      derived(evidence.ShapeBool),
			"source_zone_known":      derived(evidence.ShapeBool),
			"alertname":              upstream(evidence.ShapeString),
			"ends_at":                upstream(evidence.ShapeString),
			"ends_at_passed":         derived(evidence.ShapeBool),
			"labels_dropped":         derived(evidence.ShapeNumber),
			"silenced_by":            derived(evidence.ShapeStringList),
			"silenced_by_count":      derived(evidence.ShapeNumber),
			"inhibited_by_count":     derived(evidence.ShapeNumber),
			"muted_by_count":         derived(evidence.ShapeNumber),
			"started_before_window":  derived(evidence.ShapeBool),
			"matcher_count":          derived(evidence.ShapeNumber),
			"matcher_alertname_kind": upstream(evidence.ShapeString),
		}),
	}
}

func metricsAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindMetricSample: attrSchema(map[string]evidence.AttrRule{
			"family":            upstream(evidence.ShapeString),
			"type":              upstream(evidence.ShapeString),
			"value_text":        upstream(evidence.ShapeString),
			"value_state":       derived(evidence.ShapeString),
			"labels":            upstream(evidence.ShapeStringMap),
			"source_time_known": derived(evidence.ShapeBool),
			"source_zone_known": derived(evidence.ShapeBool),
			"value":             upstream(evidence.ShapeNumber),
			"labels_dropped":    derived(evidence.ShapeNumber),
		}),
	}
}

func kubernetesAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"state":               upstream(evidence.ShapeString),
			"ready":               upstream(evidence.ShapeBool),
			"restart_count":       upstream(evidence.ShapeNumber),
			"restarting":          derived(evidence.ShapeBool),
			"container_count":     derived(evidence.ShapeNumber),
			"terminating":         upstream(evidence.ShapeBool),
			"labels_dropped":      derived(evidence.ShapeNumber),
			"annotations_dropped": derived(evidence.ShapeNumber),
			"exit_code":           upstream(evidence.ShapeNumber),
			"restart_reason":      derived(evidence.ShapeString),
			"termination_reason":  derived(evidence.ShapeString),
			"waiting_reason":      derived(evidence.ShapeString),
			"init_container":      derived(evidence.ShapeBool),
		}),
		evidence.KindEvent: attrSchema(map[string]evidence.AttrRule{
			"event_type":           derived(evidence.ShapeString),
			"reason":               derived(evidence.ShapeString),
			"observed_at_field":    derived(evidence.ShapeString),
			"source_time_known":    derived(evidence.ShapeBool),
			"source_zone_known":    derived(evidence.ShapeBool),
			"involved_object_kind": derived(evidence.ShapeString),
			"stored_at":            upstream(evidence.ShapeString),
			"count":                upstream(evidence.ShapeNumber),
			"message":              upstream(evidence.ShapeString),
			"message_dropped":      derived(evidence.ShapeBool),
		}),
	}
}

func proxmoxAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"state":             upstream(evidence.ShapeString),
			"found":             derived(evidence.ShapeBool),
			"acl_filtered":      derived(evidence.ShapeBool),
			"source_time_known": derived(evidence.ShapeBool),
			"load1":             upstream(evidence.ShapeNumber),
			"vmid":              upstream(evidence.ShapeNumber),
			"active":            upstream(evidence.ShapeBool),
			"enabled":           upstream(evidence.ShapeBool),
		}),
		evidence.KindEvent: attrSchema(map[string]evidence.AttrRule{
			"state":                 upstream(evidence.ShapeString),
			"source_time_known":     derived(evidence.ShapeBool),
			"source_zone_known":     derived(evidence.ShapeBool),
			"current":               derived(evidence.ShapeBool),
			"started_before_window": derived(evidence.ShapeBool),
		}),
	}
}

func proxmoxBackupAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	task := attrSchema(map[string]evidence.AttrRule{
		"task_type":                          derived(evidence.ShapeString),
		"state":                              upstream(evidence.ShapeString),
		"source_time_known":                  derived(evidence.ShapeBool),
		"source_zone_known":                  derived(evidence.ShapeBool),
		"backup_window_start":                derived(evidence.ShapeString),
		"backup_window_end":                  derived(evidence.ShapeString),
		"history_scope":                      derived(evidence.ShapeString),
		"window_clamped":                     derived(evidence.ShapeBool),
		"current":                            derived(evidence.ShapeBool),
		"started_before_window":              derived(evidence.ShapeBool),
		"last_successful_backup":             derived(evidence.ShapeString),
		"last_successful_backup_at":          upstream(evidence.ShapeString),
		"last_successful_backup_age_seconds": derived(evidence.ShapeNumber),
	})
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"source_time_known":      derived(evidence.ShapeBool),
			"datastore":              derived(evidence.ShapeString),
			"total_bytes":            upstream(evidence.ShapeNumber),
			"used_bytes":             upstream(evidence.ShapeNumber),
			"avail_unknown":          derived(evidence.ShapeBool),
			"avail_unavailable":      derived(evidence.ShapeBool),
			"avail_bytes":            upstream(evidence.ShapeNumber),
			"backend_type":           upstream(evidence.ShapeString),
			"datastore_error":        derived(evidence.ShapeBool),
			"estimated_full_invalid": derived(evidence.ShapeBool),
			"estimated_full_past":    derived(evidence.ShapeBool),
			"estimated_full_at":      upstream(evidence.ShapeString),
			"maintenance_known":      derived(evidence.ShapeBool),
			"maintenance":            upstream(evidence.ShapeString),
		}),
		evidence.KindEvent:     task,
		evidence.KindCronCheck: task,
	}
}

func opnsenseAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"object":                     upstream(evidence.ShapeString),
			"state":                      upstream(evidence.ShapeString),
			"found":                      derived(evidence.ShapeBool),
			"missing":                    derived(evidence.ShapeBool),
			"reported_status":            upstream(evidence.ShapeString),
			"firmware_check_age_unknown": derived(evidence.ShapeBool),
			"check_run":                  derived(evidence.ShapeBool),
			"version":                    upstream(evidence.ShapeString),
			"reboot_required":            upstream(evidence.ShapeBool),
			"delay_known":                derived(evidence.ShapeBool),
			"loss_known":                 derived(evidence.ShapeBool),
			"stddev_known":               derived(evidence.ShapeBool),
			"delay_ms":                   upstream(evidence.ShapeNumber),
			"loss_percent":               upstream(evidence.ShapeNumber),
			"stddev_ms":                  upstream(evidence.ShapeNumber),
			"enabled":                    upstream(evidence.ShapeBool),
			"reported_running":           upstream(evidence.ShapeBool),
			"locked":                     upstream(evidence.ShapeBool),
		}),
	}
}

func adguardHomeAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"source_time_known":              derived(evidence.ShapeBool),
			"status_present":                 derived(evidence.ShapeBool),
			"running_known":                  derived(evidence.ShapeBool),
			"protection":                     upstream(evidence.ShapeString),
			"statistics_present":             derived(evidence.ShapeBool),
			"running":                        upstream(evidence.ShapeBool),
			"protection_enabled":             upstream(evidence.ShapeBool),
			"statistics_empty":               derived(evidence.ShapeBool),
			"protection_paused_remaining_ms": upstream(evidence.ShapeNumber),
			"dhcp_available":                 upstream(evidence.ShapeBool),
			"web_started_at":                 upstream(evidence.ShapeString),
			"statistics_time_units":          upstream(evidence.ShapeString),
			"statistics_bucket_count":        derived(evidence.ShapeNumber),
			"top_queried_domains_count":      derived(evidence.ShapeNumber),
			"top_clients_count":              derived(evidence.ShapeNumber),
			"top_blocked_domains_count":      derived(evidence.ShapeNumber),
			"top_upstreams_responses_count":  derived(evidence.ShapeNumber),
			"top_upstreams_avg_time_count":   derived(evidence.ShapeNumber),
			"num_dns_queries":                upstream(evidence.ShapeNumber),
			"num_blocked_filtering":          upstream(evidence.ShapeNumber),
			"num_replaced_safebrowsing":      upstream(evidence.ShapeNumber),
			"num_replaced_safesearch":        upstream(evidence.ShapeNumber),
			"num_replaced_parental":          upstream(evidence.ShapeNumber),
			"avg_processing_time_seconds":    upstream(evidence.ShapeNumber),
		}),
		evidence.KindLogLine: attrSchema(map[string]evidence.AttrRule{
			"source_time_known":  derived(evidence.ShapeBool),
			"source_zone_known":  derived(evidence.ShapeBool),
			"status":             upstream(evidence.ShapeString),
			"reason":             upstream(evidence.ShapeString),
			"cached":             upstream(evidence.ShapeBool),
			"answer_dnssec":      upstream(evidence.ShapeBool),
			"client_proto":       upstream(evidence.ShapeString),
			"elapsed_ms":         upstream(evidence.ShapeNumber),
			"elapsed_ms_unknown": derived(evidence.ShapeBool),
			"domain_key":         derived(evidence.ShapeString),
			"domain_present":     derived(evidence.ShapeBool),
			"client_key":         derived(evidence.ShapeString),
			"client_present":     derived(evidence.ShapeBool),
		}),
	}
}

func homeAssistantAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"entity":              upstream(evidence.ShapeString),
			"domain":              derived(evidence.ShapeString),
			"state":               upstream(evidence.ShapeString),
			"source_time_known":   derived(evidence.ShapeBool),
			"unit_of_measurement": upstream(evidence.ShapeString),
			"device_class":        upstream(evidence.ShapeString),
			"found":               derived(evidence.ShapeBool),
			"denied":              derived(evidence.ShapeBool),
		}),
		evidence.KindEvent: attrSchema(map[string]evidence.AttrRule{
			"entity":            upstream(evidence.ShapeString),
			"domain":            derived(evidence.ShapeString),
			"state":             upstream(evidence.ShapeString),
			"source_time_known": derived(evidence.ShapeBool),
		}),
	}
}

func tailscaleAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"device":               derived(evidence.ShapeString),
			"found":                derived(evidence.ShapeBool),
			"source_time_known":    derived(evidence.ShapeBool),
			"connected_to_control": upstream(evidence.ShapeBool),
			"last_seen":            upstream(evidence.ShapeString),
			"last_seen_invalid":    derived(evidence.ShapeBool),
			"state":                derived(evidence.ShapeString),
			"authorized":           upstream(evidence.ShapeBool),
			"update_available":     upstream(evidence.ShapeBool),
			"is_external":          upstream(evidence.ShapeBool),
			"os":                   upstream(evidence.ShapeString),
			"key_expiry_disabled":  upstream(evidence.ShapeBool),
			"expires_at":           upstream(evidence.ShapeString),
			"expires_in_seconds":   derived(evidence.ShapeNumber),
			"expires_invalid":      derived(evidence.ShapeBool),
			"key_expiry":           derived(evidence.ShapeString),
		}),
	}
}

func unifiAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"found":                  derived(evidence.ShapeBool),
			"state":                  upstream(evidence.ShapeString),
			"firmware_updatable":     upstream(evidence.ShapeBool),
			"supported":              upstream(evidence.ShapeBool),
			"source_time_known":      derived(evidence.ShapeBool),
			"heartbeat_status":       derived(evidence.ShapeString),
			"firmware_version":       upstream(evidence.ShapeString),
			"application_version":    upstream(evidence.ShapeString),
			"heartbeat_age_unknown":  derived(evidence.ShapeBool),
			"last_heartbeat":         upstream(evidence.ShapeString),
			"heartbeat_age_seconds":  derived(evidence.ShapeNumber),
			"heartbeat_time_future":  derived(evidence.ShapeBool),
			"heartbeat_stale":        derived(evidence.ShapeBool),
			"cpu_utilization_pct":    upstream(evidence.ShapeNumber),
			"memory_utilization_pct": upstream(evidence.ShapeNumber),
			"load_average_1m":        upstream(evidence.ShapeNumber),
			"load_average_5m":        upstream(evidence.ShapeNumber),
			"load_average_15m":       upstream(evidence.ShapeNumber),
			"uptime_sec":             upstream(evidence.ShapeNumber),
			"client_count":           derived(evidence.ShapeNumber),
		}),
	}
}

func opensearchAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"status":                           upstream(evidence.ShapeString),
			"source_time_known":                derived(evidence.ShapeBool),
			"timed_out":                        upstream(evidence.ShapeBool),
			"number_of_nodes":                  upstream(evidence.ShapeNumber),
			"number_of_data_nodes":             upstream(evidence.ShapeNumber),
			"active_primary_shards":            upstream(evidence.ShapeNumber),
			"active_shards":                    upstream(evidence.ShapeNumber),
			"relocating_shards":                upstream(evidence.ShapeNumber),
			"initializing_shards":              upstream(evidence.ShapeNumber),
			"unassigned_shards":                upstream(evidence.ShapeNumber),
			"delayed_unassigned_shards":        upstream(evidence.ShapeNumber),
			"number_of_pending_tasks":          upstream(evidence.ShapeNumber),
			"number_of_in_flight_fetch":        upstream(evidence.ShapeNumber),
			"task_max_waiting_in_queue_millis": upstream(evidence.ShapeNumber),
			"discovered_cluster_manager":       upstream(evidence.ShapeBool),
			"active_shards_percent_as_number":  upstream(evidence.ShapeNumber),
		}),
		evidence.KindLogLine: attrSchema(map[string]evidence.AttrRule{
			"line":              upstream(evidence.ShapeString),
			"severity_source":   derived(evidence.ShapeString),
			"source_time_known": derived(evidence.ShapeBool),
			"source_zone_known": derived(evidence.ShapeBool),
			"severity_field":    derived(evidence.ShapeString),
			"field_":            {Shape: evidence.ShapeString, Upstream: true, Prefix: true},
		}),
	}
}

func uptimeKumaAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindEndpointCheck: attrSchema(map[string]evidence.AttrRule{
			"monitor":           upstream(evidence.ShapeString),
			"found":             derived(evidence.ShapeBool),
			"state":             upstream(evidence.ShapeString),
			"source_status":     upstream(evidence.ShapeNumber),
			"source_time_known": derived(evidence.ShapeBool),
			"source_zone_known": derived(evidence.ShapeBool),
			"change":            derived(evidence.ShapeBool),
			"ping_ms":           upstream(evidence.ShapeNumber),
			"route_failed":      derived(evidence.ShapeBool),
		}),
	}
}

func scrutinyAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindResourceState: attrSchema(map[string]evidence.AttrRule{
			"disk":                  upstream(evidence.ShapeString),
			"state":                 upstream(evidence.ShapeString),
			"found":                 derived(evidence.ShapeBool),
			"archived":              upstream(evidence.ShapeBool),
			"device_status":         upstream(evidence.ShapeNumber),
			"failed_smart":          derived(evidence.ShapeBool),
			"failed_scrutiny":       derived(evidence.ShapeBool),
			"passed_override":       derived(evidence.ShapeBool),
			"unknown_status_bits":   derived(evidence.ShapeBool),
			"smart_present":         upstream(evidence.ShapeBool),
			"source_time_known":     derived(evidence.ShapeBool),
			"source_zone_known":     derived(evidence.ShapeBool),
			"collector_date":        upstream(evidence.ShapeString),
			"collector_age_seconds": derived(evidence.ShapeNumber),
			"collector_stale":       derived(evidence.ShapeBool),
			"collector_date_future": derived(evidence.ShapeBool),
			"temperature_c":         upstream(evidence.ShapeNumber),
			"power_on_hours":        upstream(evidence.ShapeNumber),
			"record_valid":          derived(evidence.ShapeBool),
		}),
	}
}

func grafanaAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindEvent: attrSchema(map[string]evidence.AttrRule{
			"source_time_known": derived(evidence.ShapeBool),
			"source_zone_known": derived(evidence.ShapeBool),
			"time_end_invalid":  derived(evidence.ShapeBool),
			"time_end":          upstream(evidence.ShapeString),
			"tags":              upstream(evidence.ShapeStringList),
			"annotation_type":   derived(evidence.ShapeString),
			"history_only":      derived(evidence.ShapeBool),
			"new_state":         upstream(evidence.ShapeString),
			"prev_state":        upstream(evidence.ShapeString),
			"alert_state_known": derived(evidence.ShapeBool),
			"text":              upstream(evidence.ShapeString),
		}),
	}
}
