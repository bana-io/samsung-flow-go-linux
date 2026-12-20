//go:build linux

package ui

const appQSS = `
QMainWindow, QScrollArea, QScrollArea > QWidget > QWidget {
	background-color: palette(window);
}

#sfHeaderBar {
	background-color: palette(window);
	border-bottom: 1px solid rgba(128, 128, 128, 0.25);
}

#sfBanner {
	background-color: rgba(53, 132, 228, 0.16);
	border-bottom: 1px solid rgba(53, 132, 228, 0.35);
}

#sfToastLabel {
	background-color: rgba(24, 24, 28, 0.92);
	color: #ffffff;
	border-radius: 18px;
	padding: 8px 18px;
	font-weight: 600;
}

#sfSwitcherTab {
	border: none;
	border-radius: 8px;
	padding: 6px 12px;
	font-weight: 600;
	background-color: transparent;
}

#sfSwitcherTab:hover {
	background-color: rgba(128, 128, 128, 0.14);
}

#sfSwitcherTab:checked {
	background-color: rgba(53, 132, 228, 0.20);
	color: palette(highlight);
}

#sfPrefsCard {
	background-color: palette(base);
	border: 1px solid rgba(128, 128, 128, 0.25);
	border-radius: 12px;
}

#sfDivider {
	background-color: rgba(128, 128, 128, 0.22);
	border: none;
}

#sfRowTitle {
	font-weight: 600;
}

QFrame[sfClass~="flow-bubble-mine"] {
	background-color: rgba(53, 132, 228, 0.18);
	border: 1px solid rgba(53, 132, 228, 0.42);
	border-radius: 16px;
	padding: 12px 14px;
}

QFrame[sfClass~="flow-bubble-peer"] {
	background-color: palette(base);
	border: 1px solid rgba(128, 128, 128, 0.32);
	border-radius: 16px;
	padding: 12px 14px;
}

QFrame[sfClass~="noti-card"] {
	background-color: palette(base);
	border: 1px solid rgba(128, 128, 128, 0.28);
	border-radius: 14px;
	padding: 10px 14px;
}

QFrame[sfClass~="passkey-card"] {
	background-color: rgba(53, 132, 228, 0.14);
	border: 2px solid #3584e4;
	border-radius: 18px;
	padding: 20px;
}

QLabel[sfClass~="passkey-digits"] {
	font-family: monospace;
	font-size: 32pt;
	font-weight: 800;
	letter-spacing: 6px;
}

QLabel[sfClass~="title-1"] {
	font-size: 20pt;
	font-weight: 700;
}

QLabel[sfClass~="title-3"] {
	font-size: 12pt;
	font-weight: 700;
}

QLabel[sfClass~="status-pill-connected"] {
	background-color: rgba(46, 194, 126, 0.22);
	color: #26a269;
	border-radius: 12px;
	padding: 4px 12px;
	font-weight: 700;
}

QLabel[sfClass~="status-pill-idle"] {
	background-color: rgba(128, 128, 128, 0.14);
	border-radius: 12px;
	padding: 4px 12px;
}

QLabel[sfClass~="meta-caption"] {
	color: rgba(128, 128, 128, 0.90);
	font-size: 9.5pt;
}

QPushButton[sfClass~="suggested-action"] {
	background-color: #3584e4;
	color: #ffffff;
	border: none;
	border-radius: 8px;
	padding: 6px 14px;
	font-weight: 600;
}

QPushButton[sfClass~="suggested-action"]:hover {
	background-color: #2a76d2;
}

QPushButton[sfClass~="suggested-action"]:disabled {
	background-color: rgba(53, 132, 228, 0.45);
}

QPushButton[sfClass~="destructive-action"] {
	background-color: #e01b24;
	color: #ffffff;
	border: none;
	border-radius: 8px;
	padding: 6px 14px;
	font-weight: 600;
}

QPushButton[sfClass~="destructive-action"]:hover {
	background-color: #c01c28;
}

QPushButton[sfClass~="pill"] {
	border-radius: 18px;
	padding: 10px 24px;
	font-size: 11pt;
}

QToolButton[sfClass~="icon-toggle"] {
	border: 1px solid transparent;
	border-radius: 8px;
	padding: 5px;
}

QToolButton[sfClass~="icon-toggle"]:checked {
	background-color: rgba(53, 132, 228, 0.22);
	border: 1px solid rgba(53, 132, 228, 0.50);
}

QProgressBar {
	background-color: rgba(128, 128, 128, 0.22);
	border: none;
	border-radius: 4px;
}

QProgressBar::chunk {
	background-color: #3584e4;
	border-radius: 4px;
}
`
