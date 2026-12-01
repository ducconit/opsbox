<template>
  <el-config-provider :locale="elLocale">
    <div class="popout-shell">
      <header class="popout-header">
        <div class="popout-title-group">
          <span class="popout-badge">{{ badgeLabel }}</span>
          <span class="popout-title">{{ spec?.title || 'OpsBox' }}</span>
        </div>
        <div class="popout-actions">
          <button
            class="popout-dock-btn"
            :disabled="!spec || docking"
            @click="onDockBack"
          >
            <PanelLeftClose :size="14" />
            <span>{{ t('tab.dockBack') }}</span>
          </button>
        </div>
      </header>

      <main class="popout-body">
        <div v-if="loadError" class="popout-error">
          {{ loadError }}
        </div>
        <Panel
          v-else-if="spec?.tabType === 'terminal' && panel"
          :key="panel.id"
          :panel="panel"
          :show-header="false"
          :is-active="true"
        />
        <FileTabContent
          v-else-if="spec?.tabType === 'sftp' && panel"
          :key="panel.id"
          :panel-id="panel.id"
        />
        <WorkspaceContent
          v-else-if="spec?.tabType === 'workspace' && activePopoutWorkspace"
          :key="activePopoutWorkspace.id"
          :tab="activePopoutWorkspace"
        />
        <Panel
          v-else-if="spec?.tabType === 'workspace' && downgradedTerminalPanel"
          :key="downgradedTerminalPanel.id"
          :panel="downgradedTerminalPanel"
          :show-header="false"
          :is-active="true"
        />
      </main>
    </div>
  </el-config-provider>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ElConfigProvider } from 'element-plus'
import en from 'element-plus/es/locale/lang/en'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import vi from 'element-plus/es/locale/lang/vi'
import { PanelLeftClose } from '@lucide/vue'
import { Window } from '@wailsio/runtime'
import { useI18n } from '../i18n'
import { msg } from '../services/message'
import { usePanelStore } from '../stores/panelStore'
import { useSessionStore } from '../stores/sessionStore'
import { useTabStore } from '../stores/tabStore'
import { useSettingsStore } from '../stores/settingsStore'
import { disposeTerminal } from '../services/terminalManager'
import { GetPopoutSpec, DockPopoutWindow, SyncPopoutPanels, ListSessions } from '../../bindings/github.com/ys-ll/uniterm/app'
import type { ConnectionConfig, LayoutNode, Panel as PanelModel, PanelType, WorkspaceTab } from '../types/workspace'
import { remapLayoutPanelIds } from '../utils/popoutUtils'
import Panel from './Panel.vue'
import FileTabContent from './FileTabContent.vue'
import WorkspaceContent from './WorkspaceContent.vue'

interface PopoutPanelData {
  panelId: string
  title: string
  sessionId: string
  protocol: string
  connectionId?: string
  config?: ConnectionConfig | null
  snapshot?: string
}

interface PopoutSpecData {
  windowId: string
  tabType: string
  title: string
  sessionId: string
  protocol: string
  panelId: string
  connectionId?: string
  config?: ConnectionConfig | null
  initialPath?: string
  snapshot?: string
  initialLeftSessionId?: string
  initialLeftTitle?: string
  layoutJson?: string
  panels?: PopoutPanelData[]
  activePanelId?: string
}

const props = defineProps<{
  windowId: string
}>()

const { t, locale } = useI18n()
const panelStore = usePanelStore()
const sessionStore = useSessionStore()
const tabStore = useTabStore()
const settingsStore = useSettingsStore()

const elLocale = computed(() => {
  if (locale.value === 'zh-CN') return zhCn
  if (locale.value === 'vi') return vi
  return en
})

const spec = ref<PopoutSpecData | null>(null)
const panel = ref<PanelModel | null>(null)
const workspaceTab = ref<WorkspaceTab | null>(null)
const loadError = ref('')
const docking = ref(false)

const badgeLabel = computed(() => {
  if (spec.value?.tabType === 'sftp') return 'SFTP'
  if (spec.value?.tabType === 'workspace') return 'WS'
  return 'TTY'
})

// Live workspace view (handles split edits, 2->1 panel auto-conversion in tabStore, and emptying).
const activePopoutWorkspace = computed<WorkspaceTab | null>(() => {
  if (spec.value?.tabType !== 'workspace' || !workspaceTab.value) return null
  const found = tabStore.tabs.find(t => t.id === workspaceTab.value!.id)
  return found && found.type === 'workspace' ? (found as WorkspaceTab) : null
})

const downgradedTerminalPanel = computed<PanelModel | null>(() => {
  if (spec.value?.tabType !== 'workspace' || activePopoutWorkspace.value || !workspaceTab.value) return null
  const term = tabStore.tabs.find(t => t.type === 'terminal')
  if (!term || !('panelId' in term)) return null
  return panelStore.getPanel(term.panelId) || null
})

function collectLiveWorkspaceState(): { layout: { root: LayoutNode }; activePanelId: string; panels: PopoutPanelData[] } {
  const ws = activePopoutWorkspace.value
  if (ws) {
    const panels = ws.panelIds
      .map(pid => panelStore.getPanel(pid))
      .filter((p): p is PanelModel => !!p && !!p.sessionId)
      .map(p => ({
        panelId: p.id,
        title: p.title,
        sessionId: p.sessionId!,
        protocol: p.type,
        connectionId: p.config?.id || '',
        config: (p.config as any) || undefined,
        snapshot: sessionStore.getData(p.sessionId!),
      }))
    return {
      layout: ws.layout,
      activePanelId: ws.activePanelId || panels[0]?.panelId || '',
      panels,
    }
  }
  const single = downgradedTerminalPanel.value
  if (single && single.sessionId) {
    return {
      layout: { root: { type: 'leaf', panelId: single.id } },
      activePanelId: single.id,
      panels: [{
        panelId: single.id,
        title: single.title,
        sessionId: single.sessionId,
        protocol: single.type,
        connectionId: single.config?.id || '',
        config: (single.config as any) || undefined,
        snapshot: sessionStore.getData(single.sessionId),
      }],
    }
  }
  return { layout: { root: { type: 'leaf', panelId: '' } }, activePanelId: '', panels: [] }
}

watch(
  () => {
    if (spec.value?.tabType !== 'workspace' || !workspaceTab.value) return ''
    return collectLiveWorkspaceState().panels.map(p => `${p.panelId}:${p.sessionId}`).join('|')
  },
  (_sig, prev) => {
    if (prev === undefined) return
    if (spec.value?.tabType !== 'workspace' || !workspaceTab.value || docking.value) return
    const livePanels = collectLiveWorkspaceState().panels.map(p => ({ ...p, snapshot: '' }))
    SyncPopoutPanels(props.windowId, livePanels)?.catch?.(() => {})
  },
)

onMounted(async () => {
  settingsStore.applyTheme?.()
  try {
    const loaded = (await GetPopoutSpec(props.windowId)) as PopoutSpecData
    spec.value = loaded
    const winTitle = loaded.title ? `${loaded.title} — OpsBox` : 'OpsBox'
    document.title = winTitle
    Window.SetTitle(winTitle)

    if (loaded.tabType === 'workspace' && loaded.panels?.length) {
      const idMap = new Map<string, string>()
      const newPanelIds: string[] = []
      const sessionIds: string[] = []
      for (const ps of loaded.panels) {
        const p = panelStore.createPanel(ps.config || null, (ps.protocol || 'ssh') as PanelType)
        panelStore.updateTitle(p.id, ps.title || p.title)
        panelStore.bindSession(p.id, ps.sessionId)
        idMap.set(ps.panelId, p.id)
        newPanelIds.push(p.id)
        sessionIds.push(ps.sessionId)

        sessionStore.initSession(ps.sessionId)
        if (ps.snapshot) {
          sessionStore.appendData(ps.sessionId, ps.snapshot)
        }
      }

      let layout: { root: LayoutNode } = { root: { type: 'leaf', panelId: newPanelIds[0] } }
      if (loaded.layoutJson) {
        try {
          const parsed = JSON.parse(loaded.layoutJson) as { root?: LayoutNode }
          if (parsed?.root) {
            layout = { root: remapLayoutPanelIds(parsed.root, idMap) }
          }
        } catch { /* fallback to first leaf */ }
      }

      const ws = tabStore.createWorkspaceTab(loaded.title || 'Workspace', newPanelIds, layout)
      ws.activePanelId = (loaded.activePanelId && idMap.get(loaded.activePanelId)) || newPanelIds[0] || null
      for (const pid of newPanelIds) {
        panelStore.movePanelToTab(pid, ws.id)
      }

      try {
        const sessions = await ListSessions()
        for (let i = 0; i < sessionIds.length; i++) {
          const sid = sessionIds[i]
          const pid = newPanelIds[i]
          const live = sessions.find((s: { id: string; status: string }) => s.id === sid)
          if (live?.status) {
            sessionStore.updateStatus(sid, live.status as any)
            panelStore.updateStatus(pid, live.status as any)
          }
        }
      } catch { /* live status events still arrive over Wails */ }

      workspaceTab.value = ws
      return
    }

    const p = panelStore.createPanel(
      loaded.config || null,
      (loaded.protocol || (loaded.tabType === 'sftp' ? 'sftp' : 'ssh')) as PanelType,
    )
    panelStore.updateTitle(p.id, loaded.title || p.title)
    panelStore.bindSession(p.id, loaded.sessionId)
    if (loaded.initialPath) p.initialPath = loaded.initialPath
    if (loaded.initialLeftSessionId) p.initialLeftSessionId = loaded.initialLeftSessionId
    if (loaded.initialLeftTitle) p.initialLeftTitle = loaded.initialLeftTitle

    sessionStore.initSession(loaded.sessionId)
    if (loaded.tabType === 'terminal' && loaded.snapshot) {
      // Seed raw ANSI stream before mounting BaseTerminal so its initial
      // mount path replays full formatting once without duplication.
      sessionStore.appendData(loaded.sessionId, loaded.snapshot)
    }
    try {
      const sessions = await ListSessions()
      const live = sessions.find((s: { id: string; status: string }) => s.id === loaded.sessionId)
      if (live?.status) {
        sessionStore.updateStatus(loaded.sessionId, live.status as any)
        panelStore.updateStatus(p.id, live.status as any)
      }
    } catch { /* live status events still arrive over Wails */ }

    panel.value = panelStore.getPanel(p.id) || p
  } catch (e: any) {
    loadError.value = e?.toString?.() || 'Failed to load detached session'
  }
})

async function onDockBack() {
  if (!spec.value || docking.value) return
  docking.value = true
  try {
    if (spec.value.tabType === 'workspace' && workspaceTab.value) {
      const live = collectLiveWorkspaceState()
      await DockPopoutWindow(props.windowId, {
        layoutJson: JSON.stringify(live.layout),
        activePanelId: live.activePanelId,
        panels: live.panels,
      })
      for (const ps of live.panels) {
        disposeTerminal(ps.sessionId)
        sessionStore.removeSession(ps.sessionId)
      }
      return
    }

    const sid = spec.value.sessionId
    const snapshot = spec.value.tabType === 'terminal' && sid
      ? sessionStore.getData(sid)
      : ''
    await DockPopoutWindow(props.windowId, { snapshot })
    if (spec.value.tabType === 'terminal' && sid) {
      disposeTerminal(sid)
      sessionStore.removeSession(sid)
    }
  } catch (e: any) {
    msg.error(e?.toString?.() || 'Failed to dock window')
  } finally {
    docking.value = false
  }
}
</script>

<style scoped>
.popout-shell {
  display: flex;
  flex-direction: column;
  width: 100vw;
  height: 100vh;
  overflow: hidden;
  background: var(--bg-base);
  color: var(--text-primary);
}
.popout-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  height: 2.375rem;
  padding: 0 0.75rem;
  background: var(--bg-titlebar);
  border-bottom: 1px solid var(--border-subtle);
  flex-shrink: 0;
  gap: 0.75rem;
}
.popout-title-group {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  min-width: 0;
}
.popout-badge {
  font-size: 0.6875rem;
  font-weight: 600;
  padding: 0.125rem 0.375rem;
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  color: var(--text-secondary);
}
.popout-title {
  font-size: 0.8125rem;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.popout-dock-btn {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.25rem 0.625rem;
  font-size: 0.75rem;
  font-weight: 500;
  color: var(--text-primary);
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.popout-dock-btn:hover:not(:disabled) {
  background: var(--bg-hover);
  border-color: var(--border-hover);
}
.popout-dock-btn:disabled {
  opacity: 0.5;
  cursor: default;
}
.popout-body {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.popout-error {
  padding: 2rem;
  text-align: center;
  color: var(--text-muted);
  font-size: 0.875rem;
}
</style>
