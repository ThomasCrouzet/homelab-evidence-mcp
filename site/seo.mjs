// Search titles and meta descriptions by slug. The sync step applies them. A
// page with a title here keeps its H1 text as sidebar label. Keep each
// description between 50 and 160 ASCII characters.
export const seo = {
  'sources/adguard-home': {
    title: 'AdGuard Home over MCP, read-only',
    description:
      'Read the DNS protection state and the statistics of AdGuard Home, with an optional bounded query log.',
  },
  'sources/alertmanager': {
    title: 'Alertmanager over MCP, read-only',
    description:
      'Read the active alerts and the silences that match fixed Alertmanager filters.',
  },
  'sources/beszel': {
    title: 'Beszel over MCP, read-only',
    description:
      'Read the host snapshot of one system from the Beszel hub.',
  },
  'sources/docker': {
    title: 'Docker Engine over MCP, read-only',
    description:
      'Read the container state of one Docker Engine through a read-limited socket proxy.',
  },
  'sources/gatus': {
    title: 'Gatus over MCP, read-only',
    description:
      'Read the endpoint checks of Gatus: the result, the HTTP status, and the errors of each configured endpoint.',
  },
  'sources/gotify': {
    title: 'Gotify over MCP, read-only',
    description:
      'Read the messages that Gotify keeps for one application.',
  },
  'sources/grafana': {
    title: 'Grafana over MCP, read-only',
    description:
      'Read the annotations and the alert state history of Grafana inside one fixed scope.',
  },
  'sources/healthchecks': {
    title: 'Healthchecks over MCP, read-only',
    description:
      'Read the state of cron jobs and heartbeats from Healthchecks, with optional dated transitions.',
  },
  'sources/home-assistant': {
    title: 'Home Assistant over MCP, read-only',
    description:
      'Read the state of allowlisted Home Assistant entities, with optional bounded history and logbook reads.',
  },
  'sources/kubernetes': {
    title: 'Kubernetes over MCP, read-only',
    description:
      'Read the pod state and the events of allowlisted Kubernetes namespaces.',
  },
  'sources/loki': {
    title: 'Loki over MCP, read-only',
    description:
      'Read the log lines that match one fixed Loki selector for each service.',
  },
  'sources/metrics': {
    title: 'Prometheus and OpenMetrics endpoints over MCP, read-only',
    description:
      'Read allowlisted metric families from one Prometheus or OpenMetrics text endpoint, without a Prometheus server.',
  },
  'sources/ntfy': {
    title: 'ntfy over MCP, read-only',
    description:
      'Read the notifications that an ntfy server keeps for one configured topic.',
  },
  'sources/opensearch': {
    title: 'OpenSearch over MCP, read-only',
    description:
      'Read the cluster health of OpenSearch or Elasticsearch, and the results of one fixed log search.',
  },
  'sources/opnsense': {
    title: 'OPNsense over MCP, read-only',
    description:
      'Read the firmware, gateway, interface, and service state of an OPNsense firewall.',
  },
  'sources/prometheus': {
    title: 'Prometheus over MCP, read-only',
    description:
      'Read fixed PromQL queries, named rules, and their alerts from Prometheus.',
  },
  'sources/proxmox': {
    title: 'Proxmox VE over MCP, read-only',
    description:
      'Read the state of named nodes, guests, and storages, and the recent tasks, from Proxmox VE.',
  },
  'sources/proxmox-backup': {
    title: 'Proxmox Backup Server over MCP, read-only',
    description:
      'Read the state of one datastore and its recent tasks from Proxmox Backup Server.',
  },
  'sources/scrutiny': {
    title: 'Scrutiny over MCP, read-only',
    description:
      'Read the health snapshot of named disks from Scrutiny.',
  },
  'sources/tailscale': {
    title: 'Tailscale over MCP, read-only',
    description:
      'Read the control-plane state of named Tailscale devices.',
  },
  'sources/unifi': {
    title: 'UniFi Network over MCP, read-only',
    description:
      'Read the state of named UniFi devices from a local console, with an optional client count.',
  },
  'sources/uptime-kuma': {
    title: 'Uptime Kuma over MCP, read-only',
    description:
      'Read the monitor heartbeats of one public Uptime Kuma status page.',
  },
  'why-did-my-service-go-down': {
    title: 'Why did my self-hosted service go down?',
    description:
      'Find why a Docker or systemd service went down: exit codes, logs, memory kills, full disks, and a timeline of facts.',
  },
};
