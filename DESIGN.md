# DESIGN.md — Project Design System & UI Contract

## 1. Brand & Aesthetic Direction
- **Product Domain**: Local-first cross-platform DevOps desktop workspace (**OpsBox**, forked from `ys-ll/uniterm`).
- **Visual Persona**: High-density operational desktop workbench (VS Code Dark Modern / Deep Blue / Clean Light chrome) pairing native-feeling desktop panels with Element Plus controls and xterm.js terminal panes.
- **Theme Support**: Three CSS custom-property themes controlled via `[data-theme]` on the root element:
  - Default Dark (`:root`)
  - Deep Blue (`[data-theme="deep-blue"]`)
  - Light (`[data-theme="light"]`)
- **Information Density**: Compact desktop control sizing (`1.75rem` / `28px` inputs and standard components) with monospace metrics/IDs/IPs.
- **Anti-Goals (Visual Prohibitions)**:
  - No ad-hoc hex colors in Vue components outside the CSS custom properties defined in `frontend/src/style.css`.
  - No Tailwind CSS utility classes (Tailwind is not installed in `frontend/package.json`).
  - No bypassing Element Plus theme bridge variables (`--el-*`) with hard-coded Element Plus light defaults.
  - No generic placeholder images or mixed icon sets outside `@lucide/vue` and `@element-plus/icons-vue`.

---

## 2. Semantic Color Tokens (`CSS Variables`)
- **Source of Truth File**: `frontend/src/style.css`

| Semantic Role | CSS Variable | Dark (`:root`) | Deep Blue (`[data-theme="deep-blue"]`) | Light (`[data-theme="light"]`) | Usage |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Base Canvas** | `--bg-base` | `#101010` | `#0b1322` | `#ffffff` | Main window floor |
| **Elevated Surface** | `--bg-elevated` | `#252525` | `#14223c` | `#f8f8f8` | Sidebars, elevated panels |
| **Primary Surface** | `--bg-surface` | `#303030` | `#1d3050` | `#ebebeb` | Cards, panels, inputs |
| **Overlay Surface** | `--bg-overlay` | `#383838` | `#263b64` | `#f2f2f2` | Popovers, menus, dialogs |
| **Titlebar** | `--bg-titlebar` | `#181818` | `#0d1727` | `#ededed` | Window chrome / tab bar |
| **Primary Text** | `--text-primary` | `#f4f4f4` | `#e8eef8` | `#101010` | Headings, active labels |
| **Secondary Text** | `--text-secondary` | `#dedede` | `#c8d5e8` | `#262626` | Body text, table values |
| **Muted Text** | `--text-muted` | `#b8b8b8` | `#93a8c8` | `#505050` | Subtitles, metadata |
| **Disabled Text** | `--text-disabled` | `#888888` | `#6b84a8` | `#777777` | Placeholders, disabled controls |
| **Accent Primary** | `--accent` | `#3794ff` | `#4e9dff` | `#0078d4` | Primary CTA, focus rings, active highlights |
| **Informational** | `--info` | `#4c9df0` | `#69a9f0` | `#006ab1` | Links, secondary info badges |
| **Status: Success** | `--success` | `#34d399` | `#34d399` | `#107c41` | Connected state, completed transfers |
| **Status: Warning** | `--warning` | `#f59e0b` | `#f59e0b` | `#e07b00` | Caution alerts, warning tabs |
| **Status: Error** | `--error` | `#f87171` | `#f87171` | `#d13438` | Disconnected/error states, destructive actions |
| **Subtle Border** | `--border-subtle` | `#484848` | `#2e3d5c` | `#cbcbcb` | Opaque panel dividers (`1px`) |
| **Hover Border** | `--border-hover` | `#606060` | `#3d4f73` | `#b3b3b3` | Focused/hovered control borders |
| **Loading Scrim** | `--scrim` | `rgba(0, 0, 0, 0.35)` | `rgba(0, 0, 0, 0.35)` | `rgba(255, 255, 255, 0.6)` | Loading/drop overlay masks (`--el-mask-color`) |
| **Chart Series 1–4** | `--chart-1` .. `--chart-4` | `#4ade80`, `#60a5fa`, `#fbbf24`, `#a78bfa` | `#4ade80`, `#60a5fa`, `#fbbf24`, `#a78bfa` | `#16a34a`, `#2563eb`, `#d97706`, `#7c3aed` | Resource monitor series |

---

## 3. Typography & Sizing
- **UI Font (`--font-ui`)**: `-apple-system, 'Microsoft YaHei', 'PingFang SC', 'Noto Sans CJK SC', 'WenQuanYi Micro Hei', sans-serif` (`@fontsource-variable/space-grotesk` also bundled in `frontend/package.json`).
- **Monospace Font (`--font-mono`)**: `'JetBrains Mono Variable', monospace` (`@fontsource-variable/jetbrains-mono`), used for terminals, CodeMirror editors, IPs, ports, fingerprints, and command snippets.
- **Root-Relative Element Plus Type Scale**:
  - `--el-font-size-extra-small`: `0.75rem`
  - `--el-font-size-small`: `0.8125rem`
  - `--el-font-size-base`: `0.875rem`
  - `--el-font-size-medium`: `0.875rem`
  - `--el-font-size-large`: `1.125rem`
  - `--el-font-size-extra-large`: `1.25rem`
  - Always use `rem` units for UI typography so user root font-size settings scale Element Plus tables, forms, and dialogs uniformly.

---

## 4. Geometry & Element Plus Overrides
- **Two-Tier Border Radius**:
  - **Controls (`--radius-sm`)**: `0.375rem` (`6px`), mapped to `--el-border-radius-base`.
  - **Surfaces (`--radius-md`, `--radius-lg`)**: `0.5rem` (`8px`).
- **Compact Control Dimensions**:
  - `--el-input-height: 1.75rem` (`28px`)
  - `--el-component-size: 1.75rem` (`28px`)
- **Elevation & Borders**:
  - `--shadow-sm` / `--shadow-md` / `--shadow-lg` scale smoothly from Dark/Deep Blue to lighter alpha in Light mode.
  - Prefer opaque `1px` `--border-subtle` borders across docked panels; use `--el-mask-color: var(--scrim)` to prevent white flashes during loading states.

---

## 5. Iconography & OpsBox Brand Assets
- **Icon Libraries**: `@lucide/vue` and `@element-plus/icons-vue`.
- **Staged OpsBox Brand Assets (`branding/`)**:
  - `branding/opsbox-logo.png`: `1024x1024` RGBA PNG application icon (target for `build/appicon.png` during rebrand).
  - `branding/opsbox-logo.svg`: `512x512` vector emblem for README, docs, and tray icon generation.
  - `branding/opsbox-og.png`: `1280x640` GitHub social preview banner.
- **OpsBox Brand Identity Anchor**: Deep Obsidian Slate (`#0B1120` / `#090E1A`), Emerald-to-Cyan accent (`#10B981` -> `#22D3EE`), geometric isometric cube enclosing a minimalist `>_` terminal prompt.
