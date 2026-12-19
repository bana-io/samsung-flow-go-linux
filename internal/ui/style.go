//go:build linux

package ui

const appCSS = `
.flow-bubble-mine {
	background-color: alpha(@accent_bg_color, 0.20);
	border: 1px solid alpha(@accent_bg_color, 0.40);
	border-radius: 16px;
	padding: 12px 14px;
}

.flow-bubble-peer {
	background-color: @card_bg_color;
	border: 1px solid alpha(@borders, 0.65);
	border-radius: 16px;
	padding: 12px 14px;
}

.noti-card {
	background-color: @card_bg_color;
	border: 1px solid alpha(@borders, 0.55);
	border-radius: 14px;
	padding: 10px 14px;
}

.passkey-card {
	background-color: alpha(@accent_bg_color, 0.14);
	border: 2px solid @accent_bg_color;
	border-radius: 18px;
	padding: 20px;
}

.passkey-digits {
	font-family: monospace;
	font-size: 36pt;
	font-weight: 800;
	letter-spacing: 6px;
}

.status-pill-connected {
	background-color: alpha(@success_bg_color, 0.22);
	color: @success_color;
	border-radius: 999px;
	padding: 4px 12px;
	font-weight: 700;
}

.status-pill-idle {
	background-color: alpha(@window_fg_color, 0.08);
	border-radius: 999px;
	padding: 4px 12px;
}

.meta-caption {
	opacity: 0.68;
	font-size: 9.5pt;
}
`
