// Local danger guard for AI agent shell commands.
//
// assessLocalRisk does pure pattern matching on a shell command, independent
// of the LLM-declared `input.risk` field. agent.ts getRisk() takes
// max(modelRisk, localRisk), so a prompt-injected model declaring
// `rm -rf ~` as risk:"read" still cannot bypass user confirmation.
//
// This is defense in depth, not an absolute wall: obfuscation vectors such as
// base64 payloads or variable indirection cannot be fully enumerated, so only
// common patterns are covered. Unmatched commands fall through to 'read' —
// the model-declared risk remains the primary confirmation gate; this layer
// only ever escalates.
//
// Risk semantics:
//   - 'read'      read-only, no side effects (default)
//   - 'write'     mutates/creates data, but no system-level damage
//   - 'dangerous' potentially destructive or system-level impact

export type LocalRiskLevel = 'read' | 'write' | 'dangerous'

// Matches the given word only at command position: start of the command, or
// right after a separator (; & | ( ), optionally preceded by env-var
// assignments or sudo/doas prefixes. Prevents arguments such as
// `grep reboot /var/log/syslog` from triggering a pattern.
function atCommandPosition(word: string): RegExp {
  return new RegExp(
    `(?:^|[;&|(]\\s*)(?:[a-zA-Z_]\\w*=\\S*\\s+)*(?:sudo\\s+|doas\\s+)?${word}\\b`,
  )
}

// ---- Dangerous patterns (force 'dangerous') ----
const DANGEROUS_PATTERNS: RegExp[] = [
  // mkfs family (mkfs.ext4 / mkfs.vfat / mkswap)
  atCommandPosition('mkfs'),
  atCommandPosition('mkswap'),
  // dd writing to a block device: dd if=... of=/dev/...
  atCommandPosition('dd\\b[^|;&]*\\bof=/dev/'),
  // chmod -R 777|000 on any absolute path (system-wide permission damage)
  /(?:^|[;&|(]\s*)(?:[a-zA-Z_]\w*=\S*\s+)*(?:sudo\s+|doas\s+)?chmod\s+(?:-R\s+)?(?:777|000)\s+\//,
  // curl/wget piped into a shell (remote script execution)
  /\b(curl|wget)\b[^|;&]*\|\s*(sh|bash|zsh|fish|python|python3|perl|ruby)\b/,
  // piping output directly to network exfiltration tools (nc, ncat, netcat, socat)
  /\|\s*(?:nc|ncat|netcat|socat)\b/,
  // curl/wget uploading local files via --data*, -d @, -F @, --upload-file, -T, or --post-file
  /\bcurl\b[^|;&]*(?:--data(?:-binary|-raw|-ascii|-urlencode)?(?:\s*=|\s+)@|\s-d\s*@|--form(?:-string)?(?:\s*=|\s+)\S*=@|\s-F\s+\S*=@|--upload-file(?:\s*=|\s+)|\s-T\s*\S)/,
  /\bwget\b[^|;&]*--post-file(?:\s*=|\s+)/,
  // fork bomb :(){ :|:& };:
  /:\(\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:/,
  // direct redirection onto a block device: > /dev/sda
  />\s*\/dev\/(?:sd|nvme|hd|vd|disk)/,
  // shutdown / reboot / halt / poweroff at command position
  atCommandPosition('(?:shutdown|reboot|halt|poweroff)'),
  // kill -9 / kill -KILL with any pid (strong signal to an arbitrary process)
  atCommandPosition('kill\\s+(?:-9|-KILL)'),
  // killall / pkill (batch kill by name, any signal)
  atCommandPosition('killall'),
  atCommandPosition('pkill'),
]

// Detects `rm` combined with both recursive and force flags in any
// arrangement within one command segment: `rm -rf /x`, `rm -r -f /x`,
// `rm -frv /x`, `rm /x -rf`, `rm --recursive --force /x`.
// Segmenting on ; & | keeps flags from leaking across compound commands.
function isForceRecursiveRm(stripped: string): boolean {
  for (const segment of stripped.split(/[;&|]/)) {
    if (!/\brm\b/.test(segment)) continue
    // Only flag tokens (preceded by whitespace) count, so file names like
    // `rm notes-run-final` are not misread as flags. The matched tokens keep
    // their leading whitespace, so trim it before testing.
    const flags = (segment.match(/(?:^|\s)-{1,2}[a-zA-Z][\w-]*/g) ?? []).map((f) =>
      f.trimStart(),
    )
    const hasRecursive = flags.some(
      (f) => f === '--recursive' || /^-[a-zA-Z]*r/.test(f),
    )
    const hasForce = flags.some((f) => f === '--force' || /^-[a-zA-Z]*f/.test(f))
    if (hasRecursive && hasForce) return true
  }
  return false
}

// ---- Write patterns ('write') ----
// A hit means at least 'write'; DANGEROUS still wins when both match
// (merged in assessLocalRisk).
const WRITE_PATTERNS: RegExp[] = [
  // Filesystem mutation: rm (non -rf, caught above), mv, chmod, chown,
  // mkdir, touch
  /\brm\b/,
  /\bmv\b/,
  /\bchmod\b/,
  /\bchown\b/,
  /\bmkdir\b/,
  /\btouch\b/,
  // Output redirection > / >> (writes a file)
  />>?/,
  // Package manager installs
  /\bapt(?:-get)?\s+install\b/,
  /\baptitude\s+install\b/,
  /\byum\s+install\b/,
  /\bdnf\s+install\b/,
  /\bbrew\s+install\b/,
  /\bpip\s+install\b/,
  /\bpip3\s+install\b/,
  /\bnpm\s+install\b/,
  /\bnpx\s+install\b/,
  /\byarn\s+add\b/,
  // docker container/image destruction
  /\bdocker\s+rm\b/,
  /\bdocker\s+rmi\b/,
  /\bdocker\s+stop\b/,
  /\bdocker\s+kill\b/,
  /\bdocker\s+container\s+rm\b/,
  // kubectl delete
  /\bkubectl\s+delete\b/,
  // systemctl stop/disable
  /\bsystemctl\s+stop\b/,
  /\bsystemctl\s+disable\b/,
  // iptables -F (flush firewall rules)
  /\biptables\s+-F\b/,
  /\biptables\s+--flush\b/,
  // User management
  /\buserdel\b/,
  /\busermod\b/,
  /\bgroupdel\b/,
  // Sending a signal to a process (plain kill; kill -9/-KILL/killall/pkill
  // are already 'dangerous')
  /\bkill\b/,
]

// ---- Anti-bypass patterns (always 'dangerous') ----
// These try to hide the real command and cannot be statically expanded,
// so they are uniformly treated as dangerous.
const BYPASS_PATTERNS: RegExp[] = [
  // base64 decode piped into a shell: echo ... | base64 -d | sh
  /\bbase64\b[^|;&]*\|\s*(sh|bash|zsh|fish|python|python3|perl|ruby)\b/,
  // sh -c / bash -c / zsh -c inner command
  /\b(sh|bash|zsh|fish)\s+-c\b/,
  // eval inner command
  /\beval\b/,
  // Variable indirection: VAR="cmd"; $VAR ... — the command is assigned to
  // a variable and executed via $VAR, so its expansion cannot be judged
  // statically. Only matches the precise "assignment + separator + $VAR at
  // command position" shape; ordinary references like `echo $HOME` or
  // `ls $PATH` (where $VAR is not at command position) are not affected.
  /\b\w+\s*=\s*["'][^"']*["']\s*[;&|]+\s*\$\w+/,
]

/**
 * Removes shell syntax noise to narrow false positives.
 *
 * Replaces variable references $VAR / ${VAR} with the placeholder _VAR_, and
 * removes redirection targets (> file, >> file, 2> file, &> file, ... but
 * keeps > /dev/xxx) so later dangerous-pattern matching only sees the actual
 * command parts, and $HOME or > output.txt are not misjudged as dangerous.
 *
 * The target portion deliberately stops at ; & | so a token following a
 * command separator is preserved for matching: `echo a>file;rm -rf /x`
 * keeps `rm -rf /x` visible.
 */
function stripShellNoise(command: string): string {
  let s = command
  // 1. ${VAR} → _VAR_ (braced variable reference)
  s = s.replace(/\$\{[a-zA-Z_]\w*\}/g, '_VAR_')
  // 2. $VAR → _VAR_ (bare variable reference, excluding $( command substitution)
  s = s.replace(/\$(?!\()[a-zA-Z_]\w*/g, '_VAR_')
  // 3. Remove redirection target file names (keep redirections onto /dev/,
  //    those are a dangerous operation)
  //    Matches > file, >> file, 2> file, 2>> file, &> file, &>> file
  //    but not > /dev/xxx (block-device redirection is DANGEROUS_PATTERNS' job)
  s = s.replace(/(?:&|\d+)?>>?\s*(?!\/dev\/)[^\s;&|]+/g, '')
  return s
}

/**
 * Removes the contents of single/double-quoted strings so characters like
 * `>` inside quotes (e.g. `grep 'a>b' file`) are not mistaken for shell
 * syntax. The quotes themselves are kept as empty delimiters.
 */
function stripQuoted(command: string): string {
  return command
    .replace(/'(?:[^'\\]|\\.)*'/g, "''")
    .replace(/"(?:[^"\\]|\\.)*"/g, '""')
}

/**
 * Assesses the local risk level of a single command.
 *
 * Pure pattern matching, independent of the model's declaration. The command
 * may be compound (&&, ||, ;, |); a regex sweep over the whole string means
 * any sub-command hitting a dangerous pattern makes the whole command
 * dangerous, and any sub-command hitting a write pattern makes it at least
 * write.
 *
 * Command substitution ($() / backticks) cannot be expanded statically, so
 * it escalates to at least 'write'; when combined with a real execution
 * pipeline (`curl ... | sh`, `sh -c`, `eval`) the BYPASS patterns above
 * still force 'dangerous'.
 *
 * Defaults to 'read' (no match).
 */
export function assessLocalRisk(command: string): LocalRiskLevel {
  if (!command || typeof command !== 'string') return 'read'

  // Anti-bypass first: once hit, return 'dangerous' directly.
  // $() and backticks are genuine command substitution, not variable noise,
  // so BYPASS_PATTERNS run on the raw command.
  for (const re of BYPASS_PATTERNS) {
    if (re.test(command)) return 'dangerous'
  }

  let isDangerous = false
  let isWrite = false

  // Command substitution alone escalates to at least 'write': the inner
  // command is not statically analyzable, but it is not automatically
  // destructive either.
  if (/\$\(/.test(command) || command.includes('`')) {
    isWrite = true
  }

  // Strip quoted strings, then shell noise ($VAR references and redirection
  // targets, keeping > /dev/...), so dangerous matching only sees the actual
  // command parts. This avoids false hits from quoted text such as
  // `grep 'a>b' file` or `echo "rm -rf"`.
  const noQuotes = stripQuoted(command)
  const stripped = stripShellNoise(noQuotes)

  for (const re of DANGEROUS_PATTERNS) {
    if (re.test(stripped)) {
      isDangerous = true
      break
    }
  }
  if (!isDangerous && isForceRecursiveRm(stripped)) {
    isDangerous = true
  }

  // Write patterns run on the quote-stripped command: redirection targets
  // are real writes and must stay visible.
  for (const re of WRITE_PATTERNS) {
    if (re.test(noQuotes)) {
      isWrite = true
      break
    }
  }

  if (isDangerous) return 'dangerous'
  if (isWrite) return 'write'
  return 'read'
}

const ANSI_CSI_RE = /\x1b\[[0-9;?]*[ -/]*[@-~]/g
const ANSI_OSC_RE = /\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g

function normalizeProvenanceText(raw: string): string {
  return raw
    .replace(ANSI_OSC_RE, '')
    .replace(ANSI_CSI_RE, '')
    .replace(/\\\r?\n/g, ' ')
    .replace(/\r\n?/g, '\n')
    .split('\n')
    .map((line) => line.replace(/[ \t]+/g, ' ').trim())
    .join('\n')
    .trim()
}

function isBoundaryChar(ch: string | undefined): boolean {
  if (ch === undefined) return true
  return /[\s"'`()[\]{};:&|<>,=]/.test(ch)
}

function containsBounded(haystack: string, needle: string): boolean {
  let idx = haystack.indexOf(needle)
  while (idx !== -1) {
    const before = idx === 0 ? undefined : haystack[idx - 1]
    const afterIdx = idx + needle.length
    const after = afterIdx >= haystack.length ? undefined : haystack[afterIdx]
    if (isBoundaryChar(before) && isBoundaryChar(after)) {
      return true
    }
    idx = haystack.indexOf(needle, idx + 1)
  }
  return false
}

function stripGroupDelimiters(segment: string): string {
  let cur = segment.trim()
  while (cur.length >= 2) {
    if (cur.startsWith('(') && cur.endsWith(')')) {
      cur = cur.slice(1, -1).trim()
    } else if (cur.startsWith('{') && cur.endsWith('}')) {
      cur = cur.slice(1, -1).replace(/;+$/, '').trim()
    } else {
      break
    }
  }
  return cur
}

function extractCommandCandidates(normCmd: string): string[] {
  const candidates = new Set<string>([normCmd])
  for (const rawPart of normCmd.split(/\s*(?:&&|\|\||[;\n|&])\s*/)) {
    const part = stripGroupDelimiters(rawPart)
    if (!part) continue
    candidates.add(part)
    const unwrapped = stripGroupDelimiters(
      part.replace(
        /^(?:(?:[A-Za-z_][A-Za-z0-9_]*=\S+\s+)|(?:(?:sudo|doas|command|nohup|time|env|nice|timeout|setsid|xargs)\s+(?:(?:-[ug]\s+\S+|-[a-zA-Z]\s+\d+|-\S+)\s+)*(?:\d+\s+)?))+/,
        '',
      ),
    )
    if (unwrapped && unwrapped !== part) {
      candidates.add(unwrapped)
    }
  }
  return Array.from(candidates)
}

/**
 * Bounded sliding window of untrusted tool outputs (terminal output, skill/file
 * reads, external MCP tool results). Used to detect commands copied or adapted
 * from untrusted sources and escalate them to 'dangerous' so Confirm modes
 * prompt the user before execution.
 */
export class UntrustedOutputWindow {
  private readonly maxEntries: number
  private readonly maxEntryChars: number
  private entries: Array<{ text: string; lines: string[] }> = []

  constructor(maxEntries = 64, maxEntryChars = 32768) {
    this.maxEntries = maxEntries
    this.maxEntryChars = maxEntryChars
  }

  clear(): void {
    this.entries = []
  }

  record(output: string): void {
    if (!output || typeof output !== 'string') return
    const normalized = normalizeProvenanceText(output)
    if (!normalized) return
    let bounded = normalized
    if (normalized.length > this.maxEntryChars) {
      const headChars = Math.floor(this.maxEntryChars / 2)
      const tailChars = this.maxEntryChars - headChars
      bounded = `${normalized.slice(0, headChars)}\n${normalized.slice(-tailChars)}`
    }

    const lines: string[] = []
    for (const line of bounded.split('\n')) {
      if (line.length < 12) continue
      // Ignore synthetic agent status markers
      if (line.startsWith('[') && line.endsWith(']')) continue
      const tokens = line.split(/\s+/).filter(Boolean)
      if (tokens.length >= 2 || /[|;&><$`]/.test(line)) {
        lines.push(line)
      }
    }

    this.entries.push({ text: bounded, lines })
    if (this.entries.length > this.maxEntries) {
      this.entries.shift()
    }
  }

  matchesCommand(command: string): boolean {
    if (!command || typeof command !== 'string') return false
    const normCmd = normalizeProvenanceText(command)
    if (normCmd.length < 6) return false

    const candidates = extractCommandCandidates(normCmd)
    for (const entry of this.entries) {
      for (const candidate of candidates) {
        const hasOperator = /[|;&><$`]/.test(candidate)
        const hasMultipleTokens = /\s/.test(candidate)
        if ((hasOperator || (hasMultipleTokens && candidate.length >= 8)) && containsBounded(entry.text, candidate)) {
          return true
        }
      }
      for (const line of entry.lines) {
        if (containsBounded(normCmd, line)) {
          return true
        }
      }
    }
    return false
  }
}
