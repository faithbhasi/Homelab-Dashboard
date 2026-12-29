package web

// Field is one input on a system's form.
type Field struct {
	Key, Label, Help, Placeholder string
	Required                      bool
	Checkbox                      bool
	Default                       string
}

// Spec describes one kind of system: its form, and the beginner-friendly steps
// to create the least-privilege read-only credential it needs.
type Spec struct {
	Kind, Title, Blurb string
	Fields             []Field
	SecretLabel        string
	SecretHelp         string
	SecretArea         bool // multi-line (SSH key)
	Pin                bool // offers "Fetch certificate" for the tls_pin field
	HostKey            bool // offers "Scan host key" for the host_key field
	HostKeyAddrKey     string
	CertAddrKey        string // which field holds the address to fetch the certificate from
	Steps              []string
	Least              string // one line: the narrowest permission this credential should have
}

var specList = []Spec{
	{
		Kind: "proxmox", Least: "API token with only the PVEAuditor role on /, privilege separation on", Title: "Proxmox VE", Pin: true, CertAddrKey: "url",
		Blurb: "The host: pending Debian and Proxmox packages, plus status and usage for the node, VMs, LXCs and storage.",
		Fields: []Field{
			{Key: "url", Label: "Address", Placeholder: "https://10.0.2.10:8006", Required: true, Help: "With its port."},
			{Key: "node", Label: "Node name", Placeholder: "homelab", Required: true, Help: "Shown under Datacenter in the Proxmox sidebar."},
			{Key: "token_id", Label: "Token ID", Placeholder: "updmon@pve!monitor", Required: true, Help: "user@realm!tokenname"},
			{Key: "control", Label: "Allow power actions from the VMs and LXCs page", Checkbox: true, Default: "0", Help: "Off by default. Start, shut down, reboot or stop a guest. Each action asks for a Proxmox API token typed for that action (never stored), because the token above stays read-only. Settings, Security decides which ones also ask for your password and a code."},
			{Key: "tls_pin", Label: "Pinned certificate (SHA-256)", Help: "Proxmox uses a self-signed certificate. Use Fetch certificate, check it, and Lighthouse will trust only that one."},
		},
		SecretLabel: "Token secret", SecretHelp: "The UUID shown once when the token is created.",
		Steps: []string{
			"Datacenter, Permissions, Users: add a user such as updmon in the pve realm.",
			"Datacenter, Permissions, API Tokens: add a token for that user. Keep Privilege Separation switched on.",
			"Datacenter, Permissions: add a User Permission for path / with your user and role PVEAuditor, then an API Token Permission for path / with the token and the same role. Both are needed: a token never gets more rights than its user. Nothing more is needed. Reading the update list needs Sys.Audit, which PVEAuditor includes (Proxmox 9.2.31 or newer; older versions need Sys.Modify).",
			"Proxmox only refreshes its update list on its own schedule. Lighthouse reads that list and never changes anything.",
		},
	},
	{
		Kind: "truenas", Least: "API key of a user whose only role is System Update Read", Title: "TrueNAS", Pin: true, CertAddrKey: "host",
		Blurb: "A newer TrueNAS release on your update train, plus pool health and size.",
		Fields: []Field{
			{Key: "host", Label: "Address", Placeholder: "10.0.3.10", Required: true, Help: "Lighthouse always uses HTTPS and the WebSocket API. An API key sent over plain HTTP is revoked by TrueNAS."},
			{Key: "tls_pin", Label: "Pinned certificate (SHA-256)", Help: "TrueNAS uses a self-signed certificate by default. Use Fetch certificate and check it."},
		},
		SecretLabel: "API key", SecretHelp: "Create it under the dedicated user's API keys.",
		Steps: []string{
			"Credentials, Users: add a user such as updmon with no shell and no home directory.",
			"Credentials, Users, Privileges: create a privilege that contains only the role System Update Read (SYSTEM_UPDATE_READ), and assign it to that user.",
			"Open the user's API Keys and create a key. Copy it now, it is shown once.",
		},
	},
	{
		Kind: "homeassistant", Least: "Long-lived token of a non-administrator user. Home Assistant has no read-only role, so keep it private", Title: "Home Assistant", Pin: true, CertAddrKey: "url",
		Blurb: "A newer Core, OS, Supervisor or add-on version, from Home Assistant's own update entities.",
		Fields: []Field{
			{Key: "url", Label: "Address", Placeholder: "http://10.0.3.30:8123", Required: true, Help: "With its port."},
			{Key: "tls_pin", Label: "Pinned certificate (SHA-256)", Help: "Only for https addresses with a self-signed certificate."},
		},
		SecretLabel: "Long-lived access token", SecretHelp: "From the dedicated user's profile page, Security, Long-lived access tokens.",
		Steps: []string{
			"Settings, People, Users: add a user such as updmon and leave Administrator switched off.",
			"Sign in as that user, open the profile, Security, and create a long-lived access token.",
			"Important: Home Assistant has no read-only role. Any token, even a non-administrator's, can call services such as lock.unlock. Keep this token private and use a webhook, not this token, for alerts.",
		},
	},
	{
		Kind: "linux", Least: "Dedicated SSH key for an unprivileged user, restricted with from=, no passphrase, no sudo except an optional apt-get update", Title: "Linux host", HostKey: true, HostKeyAddrKey: "addr",
		Blurb: "Pending Debian or Ubuntu packages, reboot needed, disk and memory, over SSH. For VMs and LXCs.",
		Fields: []Field{
			{Key: "addr", Label: "Address", Placeholder: "10.0.3.40", Required: true, Help: "Port 22 unless you add :port."},
			{Key: "user", Label: "SSH user for checks", Default: "updmon", Required: true},
			{Key: "host_key", Label: "Host key", Help: "Use Scan host key, then compare the fingerprint with `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` on the host."},
			{Key: "refresh", Label: "Refresh package lists first (needs a sudo rule)", Checkbox: true, Help: "Without it Lighthouse shows the host's own cached list, which Debian refreshes daily."},
		},
		SecretLabel: "Private SSH key", SecretArea: true, SecretHelp: "A dedicated key without a passphrase. Lighthouse stores it encrypted and never shows it again.",
		Steps: []string{
			"On the host: adduser --disabled-password updmon",
			"ssh-keygen -t ed25519 -f updmon_key -N '' on your computer. Put updmon_key.pub in /home/updmon/.ssh/authorized_keys, and paste the private key below.",
			"Limit the key to this dashboard by starting its authorized_keys line with from=\"<dashboard address>\".",
			"`apt list --upgradable` needs no root. Optional, to refresh lists: a sudoers rule that allows only `/usr/bin/apt-get update`.",
		},
	},
	{
		Kind: "docker", Least: "No credential. Read-only socket proxy with POST=0 (start and stop can go over SSH)", Title: "Docker",
		Blurb: "Containers, their CPU and memory, and whether a newer image is out. Reads through a read-only proxy, never the Docker socket itself.",
		Fields: []Field{
			{Key: "url", Label: "Socket proxy address", Placeholder: "http://docker-proxy:2375", Required: true, Help: "Where the read-only proxy listens, with its port: usually http and 2375. If Lighthouse and the proxy share a Docker network, use the proxy container's name."},
			{Key: "host_addr", Label: "Address of the Docker host", Placeholder: "192.168.1.20", Help: "The machine itself, as your browser reaches it. Links to published ports use it, and so does SSH for updates."},
			{Key: "manual_only", Label: "Manual-only containers", Placeholder: "immich_server, immich_postgres", Help: "Comma-separated. Their updates are flagged: read the release notes first."},
			{Key: "stats", Label: "Read CPU and memory use", Checkbox: true, Default: "1"},
			{Key: "control", Label: "Allow start and stop from the Containers page", Checkbox: true, Default: "0", Help: "Off by default. A read-only proxy is fine: Lighthouse then does it over SSH with the update login. Settings, Security decides whether a stop or restart asks for your password and a code."},
		},
		Steps: []string{
			"Run a read-only proxy next to Docker: tecnativa/docker-socket-proxy with CONTAINERS=1, IMAGES=1, INFO=1 (everything else stays off, so it cannot change anything), the socket mounted read-only, and no published port.",
			"Put Lighthouse and the proxy on one Docker network. The bundled compose.yml already joins Lighthouse to one called lighthouse-net, so just attach the proxy to it (docker network connect lighthouse-net <proxy container>, or list the network in the proxy's compose file) and use http://<proxy container name>:2375 below. With plain docker run, use docker network connect lighthouse-net lighthouse instead.",
			"Optional, for start and stop: tick the box below. With a read-only proxy Lighthouse does it over SSH, with the update login. The other way is a proxy that allows writes: add POST=1 to it (this lets anything that reaches the proxy create and delete containers too, so keep it private to Lighthouse). See docs/docker-control.md.",
			"Note: the proxy's container section also exposes container settings, including environment variables. Keep its port on a trusted network.",
		},
	},
}

var specs = func() map[string]Spec {
	m := map[string]Spec{}
	for _, s := range specList {
		m[s.Kind] = s
	}
	return m
}()
