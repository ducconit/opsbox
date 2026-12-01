// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, defineComponent, nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import ElementPlus from 'element-plus'

const { mockGetPopoutSpec, mockDockPopoutWindow, mockSyncPopoutPanels, mockListSessions, mockDisposeTerminal, mockSetTitle, mockMsgError } = vi.hoisted(() => ({
  mockGetPopoutSpec: vi.fn(),
  mockDockPopoutWindow: vi.fn(),
  mockSyncPopoutPanels: vi.fn().mockResolvedValue(undefined),
  mockListSessions: vi.fn(),
  mockDisposeTerminal: vi.fn(),
  mockSetTitle: vi.fn(),
  mockMsgError: vi.fn(),
}))

vi.mock('@wailsio/runtime', () => ({
  Window: { SetTitle: mockSetTitle },
  Events: { On: vi.fn(() => () => {}), Emit: vi.fn() },
}))

vi.mock('../services/message', () => ({
  msg: {
    error: mockMsgError,
    success: vi.fn(),
    warning: vi.fn(),
  },
}))

vi.mock('../../bindings/github.com/ys-ll/uniterm/app', () => ({
  GetPopoutSpec: (...args: any[]) => mockGetPopoutSpec(...args),
  DockPopoutWindow: (...args: any[]) => mockDockPopoutWindow(...args),
  SyncPopoutPanels: (...args: any[]) => mockSyncPopoutPanels(...args),
  ListSessions: (...args: any[]) => mockListSessions(...args),
  DisableSessionOutputLog: vi.fn().mockResolvedValue(undefined),
  RegisterSessionForPanel: vi.fn().mockResolvedValue(undefined),
  UnregisterSession: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('../services/terminalManager', () => ({
  disposeTerminal: (...args: any[]) => mockDisposeTerminal(...args),
}))

vi.mock('../stores/settingsStore', () => ({
  useSettingsStore: () => ({
    applyTheme: vi.fn(),
    settings: { language: 'en' },
  }),
}))

vi.mock('./Panel.vue', () => ({
  default: defineComponent({
    name: 'PanelStub',
    props: ['panel', 'showHeader', 'isActive'],
    template: '<div class="panel-stub">{{ panel.sessionId }}</div>',
  }),
}))

vi.mock('./FileTabContent.vue', () => ({
  default: defineComponent({
    name: 'FileTabContentStub',
    props: ['panelId'],
    template: '<div class="file-tab-stub">{{ panelId }}</div>',
  }),
}))

vi.mock('./WorkspaceContent.vue', () => ({
  default: defineComponent({
    name: 'WorkspaceContentStub',
    props: ['tab'],
    template: '<div class="workspace-stub">{{ tab.name }}:{{ tab.panelIds.length }}</div>',
  }),
}))

import PopoutApp from './PopoutApp.vue'
import { usePanelStore } from '../stores/panelStore'
import { useSessionStore } from '../stores/sessionStore'
import { useTabStore } from '../stores/tabStore'

const mountedApps: ReturnType<typeof createApp>[] = []

afterEach(() => {
  mountedApps.splice(0).forEach(a => a.unmount())
  document.body.innerHTML = ''
})

async function flushAsync() {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve()
    await nextTick()
  }
}

describe('PopoutApp component', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    const tabs = useTabStore()
    tabs.tabs.splice(0)
    const panels = usePanelStore()
    for (const id of [...panels.panels.keys()]) panels.detachPanel(id)
    vi.clearAllMocks()
  })

  it('loads terminal spec, sets OS window title, seeds raw ANSI history before mounting Panel, and docks cleanly', async () => {
    mockGetPopoutSpec.mockResolvedValue({
      windowId: 'popout-7',
      tabType: 'terminal',
      title: 'prod-web',
      sessionId: 'sess-7',
      protocol: 'ssh',
      panelId: 'panel-orig',
      snapshot: '\x1b[32muser@prod:~$\x1b[0m ls\r\n',
    })
    mockListSessions.mockResolvedValue([{ id: 'sess-7', status: 'connected' }])

    const root = document.createElement('div')
    document.body.appendChild(root)
    const app = createApp(PopoutApp, { windowId: 'popout-7' })
    mountedApps.push(app)
    app.use(createPinia())
    setActivePinia(app.config.globalProperties.$pinia)
    app.use(ElementPlus)
    app.mount(root)

    await flushAsync()

    expect(mockGetPopoutSpec).toHaveBeenCalledWith('popout-7')
    expect(mockSetTitle).toHaveBeenCalledWith('prod-web — OpsBox')
    expect(document.title).toBe('prod-web — OpsBox')
    expect(root.querySelector('.panel-stub')?.textContent).toBe('sess-7')

    const sessions = useSessionStore()
    expect(sessions.getStatus('sess-7')).toBe('connected')
    expect(sessions.getData('sess-7')).toBe('\x1b[32muser@prod:~$\x1b[0m ls\r\n')

    // If DockPopoutWindow fails, live terminal & session buffer MUST stay intact.
    mockDockPopoutWindow.mockRejectedValueOnce(new Error('ipc busy'))
    const dockBtn = root.querySelector('.popout-dock-btn') as HTMLButtonElement
    dockBtn.click()
    await flushAsync()

    expect(mockDisposeTerminal).not.toHaveBeenCalled()
    expect(mockMsgError).toHaveBeenCalledTimes(1)
    expect(sessions.getData('sess-7')).toBe('\x1b[32muser@prod:~$\x1b[0m ls\r\n')

    // When DockPopoutWindow resolves, snapshot is handed back via PopoutDockUpdate and local session is disposed.
    mockDockPopoutWindow.mockResolvedValueOnce(undefined)
    dockBtn.click()
    await flushAsync()

    expect(mockDockPopoutWindow).toHaveBeenLastCalledWith('popout-7', {
      snapshot: '\x1b[32muser@prod:~$\x1b[0m ls\r\n',
    })
    expect(mockDisposeTerminal).toHaveBeenCalledWith('sess-7')
    expect(sessions.getData('sess-7')).toBe('')
  })

  it('loads workspace split layout, seeds all panel snapshots, and docks back with updated layout', async () => {
    mockGetPopoutSpec.mockResolvedValue({
      windowId: 'popout-ws-1',
      tabType: 'workspace',
      title: 'cluster-view',
      sessionId: 'ws-s1',
      protocol: 'workspace',
      panelId: 'ws-tab-1',
      activePanelId: 'old-p2',
      layoutJson: JSON.stringify({
        root: {
          type: 'split',
          direction: 'horizontal',
          sizes: [50, 50],
          children: [
            { type: 'leaf', panelId: 'old-p1' },
            { type: 'leaf', panelId: 'old-p2' },
          ],
        },
      }),
      panels: [
        { panelId: 'old-p1', title: 'node-1', sessionId: 'ws-s1', protocol: 'ssh', snapshot: 'ansi-node-1' },
        { panelId: 'old-p2', title: 'node-2', sessionId: 'ws-s2', protocol: 'ssh', snapshot: 'ansi-node-2' },
      ],
    })
    mockListSessions.mockResolvedValue([
      { id: 'ws-s1', status: 'connected' },
      { id: 'ws-s2', status: 'connected' },
    ])
    mockDockPopoutWindow.mockResolvedValueOnce(undefined)

    const root = document.createElement('div')
    document.body.appendChild(root)
    const app = createApp(PopoutApp, { windowId: 'popout-ws-1' })
    mountedApps.push(app)
    app.use(createPinia())
    setActivePinia(app.config.globalProperties.$pinia)
    app.use(ElementPlus)
    app.mount(root)

    await flushAsync()

    expect(root.querySelector('.popout-badge')?.textContent).toBe('WS')
    expect(root.querySelector('.workspace-stub')?.textContent).toBe('cluster-view:2')

    const sessions = useSessionStore()
    expect(sessions.getData('ws-s1')).toBe('ansi-node-1')
    expect(sessions.getData('ws-s2')).toBe('ansi-node-2')

    const dockBtn = root.querySelector('.popout-dock-btn') as HTMLButtonElement
    dockBtn.click()
    await flushAsync()

    expect(mockDockPopoutWindow).toHaveBeenCalledTimes(1)
    const [wid, update] = mockDockPopoutWindow.mock.calls[0]
    expect(wid).toBe('popout-ws-1')
    expect(update.panels).toHaveLength(2)
    expect(update.panels[0].snapshot).toBe('ansi-node-1')
    expect(update.panels[1].snapshot).toBe('ansi-node-2')
    expect(JSON.parse(update.layoutJson).root.children).toHaveLength(2)
    expect(mockDisposeTerminal).toHaveBeenCalledWith('ws-s1')
    expect(mockDisposeTerminal).toHaveBeenCalledWith('ws-s2')
  })

  it('syncs SyncPopoutPanels on panel removal and docks emptied workspace cleanly', async () => {
    mockSyncPopoutPanels.mockResolvedValue(undefined)
    mockGetPopoutSpec.mockResolvedValue({
      windowId: 'popout-ws-2',
      tabType: 'workspace',
      title: 'emptiable',
      sessionId: 'ws-e1',
      protocol: 'workspace',
      panelId: 'ws-tab-2',
      layoutJson: JSON.stringify({ root: { type: 'leaf', panelId: 'p1' } }),
      panels: [{ panelId: 'p1', title: 'host-1', sessionId: 'ws-e1', protocol: 'ssh', snapshot: '' }],
    })
    mockListSessions.mockResolvedValue([{ id: 'ws-e1', status: 'connected' }])
    mockDockPopoutWindow.mockResolvedValueOnce(undefined)

    const root = document.createElement('div')
    document.body.appendChild(root)
    const app = createApp(PopoutApp, { windowId: 'popout-ws-2' })
    mountedApps.push(app)
    app.use(createPinia())
    setActivePinia(app.config.globalProperties.$pinia)
    app.use(ElementPlus)
    app.mount(root)

    await flushAsync()

    const tabs = useTabStore()
    const ws = tabs.tabs[0] as any
    tabs.removePanelFromWorkspaceTab(ws.id, ws.panelIds[0])
    await flushAsync()

    expect(mockSyncPopoutPanels).toHaveBeenLastCalledWith('popout-ws-2', [])

    const dockBtn = root.querySelector('.popout-dock-btn') as HTMLButtonElement
    dockBtn.click()
    await flushAsync()

    expect(mockDockPopoutWindow).toHaveBeenCalledWith('popout-ws-2', {
      layoutJson: JSON.stringify({ root: { type: 'leaf', panelId: '' } }),
      activePanelId: '',
      panels: [],
    })
  })
})
