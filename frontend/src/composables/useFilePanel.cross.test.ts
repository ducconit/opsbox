import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'

const mockSftpCrossTransfer = vi.fn().mockResolvedValue('cross-1')
const mockSftpRetryTransfer = vi.fn().mockResolvedValue('retry-1')

vi.mock('../../bindings/github.com/ys-ll/uniterm/app', () => ({
  SftpCopy: vi.fn(),
  SftpMove: vi.fn(),
  SftpRename: vi.fn(),
  SftpRemove: vi.fn(),
  SftpMakeDir: vi.fn(),
  SftpPutContent: vi.fn(),
  SftpPut: vi.fn(),
  SftpGet: vi.fn(),
  SftpChmod: vi.fn(),
  SftpSymlink: vi.fn(),
  SftpCrossTransfer: (...args: any[]) => mockSftpCrossTransfer(...args),
  SftpLocalCopy: vi.fn(),
  SftpLocalMove: vi.fn(),
  SftpLocalRename: vi.fn(),
  SftpLocalRemove: vi.fn(),
  SftpLocalMkdir: vi.fn(),
  SftpLocalPutContent: vi.fn(),
  SftpCancelTransfer: vi.fn(),
  SftpPauseTransfer: vi.fn(),
  SftpResumeTransfer: vi.fn(),
  SftpRetryTransfer: (...args: any[]) => mockSftpRetryTransfer(...args),
  SftpDismissTransfer: vi.fn(),
  SftpListLocal: vi.fn(),
  OpenMultipleFilesDialog: vi.fn(),
  OpenDirectoryDialog: vi.fn(),
}))

vi.mock('@wailsio/runtime', () => ({
  Events: {
    On: vi.fn(() => () => {}),
    Emit: vi.fn(),
  },
}))

vi.mock('../services/message', () => ({
  msg: {
    success: vi.fn(),
    error: vi.fn(),
    warning: vi.fn(),
  },
}))

vi.mock('../stores/settingsStore', () => ({
  useSettingsStore: () => ({
    settings: { confirmBeforeDelete: false, sftpTransferPanelVisible: false },
    addSftpBookmark: vi.fn(),
    removeSftpBookmark: vi.fn(),
  }),
}))

vi.mock('../stores/localStateStore', () => ({
  useLocalStateStore: () => ({
    state: {},
    setSftpLastLocalDir: vi.fn(),
  }),
}))

vi.mock('../i18n', () => ({
  useI18n: () => ({ t: (k: string) => k }),
  t: (k: string) => k,
}))

import {
  useFilePanel,
  useFileListing,
  transferRemoteToRemote,
  remoteFileOps,
  resetSharedRemoteClipboard,
} from './useFilePanel'
import type { FileItem } from '../components/FileList.vue'
import type { TransferTaskUI } from '../stores/panelStore'

function makeConflicts(action: 'overwrite' | 'rename' | 'cancel' = 'rename') {
  return {
    conflictVisible: ref(false),
    conflictFiles: ref<string[]>([]),
    showConflictDialog: vi.fn().mockResolvedValue(action),
    resolveConflicts: vi.fn().mockResolvedValue(action),
    onConflictResolve: vi.fn(),
  }
}

function makeDialogs() {
  return {
    dlg: {} as any,
    openGeneric: vi.fn(),
    onGenericConfirm: vi.fn(),
    onGenericCancel: vi.fn(),
  }
}

describe('useFilePanel cross-VPS clipboard & transfer', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    resetSharedRemoteClipboard()
    mockSftpCrossTransfer.mockClear()
    mockSftpRetryTransfer.mockClear()
  })

  it('copies on VPS A and pastes onto VPS B via SftpCrossTransfer', async () => {
    const cwdA = ref('/var/www')
    const filesA = ref<FileItem[]>([{ name: 'app.tar.gz', isDir: false, isHidden: false, size: 10, modTime: '', mode: '-rw-r--r--', owner: '', group: '' }])
    const panelA = useFilePanel({
      sid: () => 'sid-vps-a',
      cwd: cwdA,
      files: filesA,
      refresh: vi.fn(),
      ops: remoteFileOps,
      conflicts: makeConflicts(),
      dialogs: makeDialogs(),
      transferTasks: () => [],
      bookmarkMode: 'remote',
    })

    const cwdB = ref('/opt/deploy')
    const filesB = ref<FileItem[]>([])
    const panelB = useFilePanel({
      sid: () => 'sid-vps-b',
      cwd: cwdB,
      files: filesB,
      refresh: vi.fn(),
      ops: remoteFileOps,
      conflicts: makeConflicts(),
      dialogs: makeDialogs(),
      transferTasks: () => [],
      bookmarkMode: 'remote',
    })

    panelA.onCopyToClipboard(filesA.value)
    expect(panelB.clipboardCount.value).toBe(1)

    await panelB.onPaste()

    expect(mockSftpCrossTransfer).toHaveBeenCalledTimes(1)
    expect(mockSftpCrossTransfer).toHaveBeenCalledWith(
      'sid-vps-a',
      '/var/www/app.tar.gz',
      'sid-vps-b',
      '/opt/deploy/app.tar.gz',
      false,
      false,
    )
    expect(panelB.clipboardCount.value).toBe(0)
  })

  it('cuts directory on VPS A (dimmed only on A) and moves onto VPS B with autoRename on conflict', async () => {
    const cwdA = ref('/srv/a')
    const filesA = ref<FileItem[]>([{ name: 'data', isDir: true, isHidden: false, size: 0, modTime: '', mode: 'drwxr-xr-x', owner: '', group: '' }])
    const panelA = useFilePanel({
      sid: () => 'sid-a',
      cwd: cwdA,
      files: filesA,
      refresh: vi.fn(),
      ops: remoteFileOps,
      conflicts: makeConflicts('rename'),
      dialogs: makeDialogs(),
      transferTasks: () => [],
      bookmarkMode: 'remote',
    })

    const cwdB = ref('/srv/b')
    const filesB = ref<FileItem[]>([{ name: 'data', isDir: true, isHidden: false, size: 0, modTime: '', mode: 'drwxr-xr-x', owner: '', group: '' }])
    const panelB = useFilePanel({
      sid: () => 'sid-b',
      cwd: cwdB,
      files: filesB,
      refresh: vi.fn(),
      ops: remoteFileOps,
      conflicts: makeConflicts('rename'),
      dialogs: makeDialogs(),
      transferTasks: () => [],
      bookmarkMode: 'remote',
    })

    panelA.onCutToClipboard(filesA.value)
    expect(panelA.cutItemNames.value).toEqual(['data'])
    expect(panelB.cutItemNames.value).toEqual([])

    await panelB.onPaste()

    expect(mockSftpCrossTransfer).toHaveBeenCalledWith(
      'sid-a',
      '/srv/a/data',
      'sid-b',
      '/srv/b/data (1)',
      true,
      true,
    )
  })

  it('retries failed cross-VPS task via SftpCrossTransfer instead of local SftpRetryTransfer', async () => {
    const panelB = useFilePanel({
      sid: () => 'sid-b',
      cwd: ref('/srv/b'),
      files: ref<FileItem[]>([]),
      refresh: vi.fn(),
      ops: remoteFileOps,
      conflicts: makeConflicts(),
      dialogs: makeDialogs(),
      transferTasks: () => [],
      bookmarkMode: 'remote',
    })

    const failedTask: TransferTaskUI = {
      id: 'cross-9',
      type: 'cross',
      name: 'bundle',
      localPath: '/srv/a/bundle',
      remotePath: '/srv/b/bundle',
      srcSessionId: 'sid-a',
      dstSessionId: 'sid-b',
      removeSource: true,
      percentage: 0,
      speed: '',
      eta: '',
      status: 'error',
      lastBytes: 0,
      lastTime: 0,
      total: 0,
      fileCount: 3,
      completedFiles: 1,
      currentFile: '',
      files: [],
      failedFiles: [{ path: 'a.txt', error: 'io error' }],
    }

    await panelB.onRetryTransfer(failedTask)
    expect(mockSftpRetryTransfer).not.toHaveBeenCalled()
    expect(mockSftpCrossTransfer).toHaveBeenCalledWith(
      'sid-a',
      '/srv/a/bundle',
      'sid-b',
      '/srv/b/bundle',
      true,
      true,
    )
  })

  it('resetHistory clears dirStack, canBack/canForward, cwd, and files on remote source switch', async () => {
    const list = vi.fn().mockResolvedValue({ dir: '/var/log', files: [] })
    const changeDir = vi.fn()
      .mockResolvedValueOnce({ dir: '/var/log', files: [] })
      .mockResolvedValueOnce({ dir: '/var/log/nginx', files: [{ name: 'access.log', isDir: false, isHidden: false, size: 12, modTime: '', mode: '-rw-r--r--', owner: '', group: '' }] })

    const listing = useFileListing({
      sid: () => 'sid-a',
      list,
      changeDir,
      resolveTarget: (_cwd, p) => p,
    })

    await listing.onNavigate('/var/log')
    await listing.onNavigate('/var/log/nginx')
    expect(listing.canBack.value).toBe(true)
    expect(listing.cwd.value).toBe('/var/log/nginx')
    expect(listing.files.value).toHaveLength(1)

    listing.resetHistory()
    expect(listing.canBack.value).toBe(false)
    expect(listing.canForward.value).toBe(false)
    expect(listing.cwd.value).toBe('')
    expect(listing.files.value).toHaveLength(0)
  })

  it('transferRemoteToRemote cancels cleanly without queuing when conflict dialog is cancelled', async () => {
    const res = await transferRemoteToRemote({
      sourceSessionId: 'sid-a',
      sourceDir: '/src',
      targetSessionId: 'sid-b',
      targetDir: '/dst',
      targetFiles: [{ name: 'dup.txt', isDir: false, isHidden: false, size: 1, modTime: '', mode: '', owner: '', group: '' }],
      items: [{ name: 'dup.txt', isDir: false }],
      removeSource: false,
      conflicts: makeConflicts('cancel'),
    })

    expect(res).toEqual({ queued: 0, failed: [], cancelled: true })
    expect(mockSftpCrossTransfer).not.toHaveBeenCalled()
  })
})
