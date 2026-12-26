type ToolMeta = { action: string; running: string }

const TOOL_META: Record<string, ToolMeta> = {
  read_file: { action: 'Read', running: 'Reading' },
  read_multiple_files: { action: 'Read', running: 'Reading' },
  write_file: { action: 'Write', running: 'Writing' },
  edit_file: { action: 'Edit', running: 'Editing' },
  apply_patch: { action: 'Patch', running: 'Patching' },
  append_file: { action: 'Append', running: 'Appending' },
  create_dir: { action: 'Mkdir', running: 'Creating' },
  copy_file: { action: 'Copy', running: 'Copying' },
  list_dir: { action: 'List', running: 'Listing' },
  tree: { action: 'Tree', running: 'Scanning' },
  find_files: { action: 'Find', running: 'Finding' },
  glob: { action: 'Find', running: 'Finding' },
  grep: { action: 'Search', running: 'Searching' },
  get_file_info: { action: 'Inspect', running: 'Inspecting' },
  delete_file: { action: 'Delete', running: 'Deleting' },
  move_file: { action: 'Move', running: 'Moving' },
  run_shell: { action: 'Run', running: 'Running' },
  preview_app: { action: 'Preview', running: 'Starting preview' },
  open_preview: { action: 'Open preview', running: 'Opening preview' },
  android_preview: { action: 'Android', running: 'Running Android preview' },
  android_apps: { action: 'Android apps', running: 'Managing Android apps' },
  android_screen: { action: 'Android screen', running: 'Inspecting Android screen' },
  android_input: { action: 'Android input', running: 'Sending Android input' },
  android_ui: { action: 'Android UI', running: 'Inspecting Android UI' },
  android_logs: { action: 'Android logs', running: 'Reading Android logs' },
  android_device: { action: 'Android device', running: 'Managing Android device' },
  android_test: { action: 'Android test', running: 'Running Android test' },
  update_plan: { action: 'Plan', running: 'Planning' },
  set_task_report: { action: 'Report', running: 'Updating report' },
  use_skill: { action: 'Skill', running: 'Loading skill' },
  git_init: { action: 'Git init', running: 'Initializing' },
  git_status: { action: 'Git status', running: 'Checking git' },
  git_diff: { action: 'Git diff', running: 'Diffing' },
  git_log: { action: 'Git log', running: 'Reading log' },
  git_branch: { action: 'Git branch', running: 'Branching' },
  git_commit: { action: 'Git commit', running: 'Committing' },
  git_push: { action: 'Git push', running: 'Pushing' },
  git_pull: { action: 'Git pull', running: 'Pulling' },
  webfetch: { action: 'Fetch', running: 'Fetching' },
  delegate_task: { action: 'Delegate', running: 'Delegating' },
  open_image: { action: 'View image', running: 'Opening image' },
  preview_image: { action: 'Preview image', running: 'Creating preview' },
  display_image: { action: 'Show image', running: 'Showing image' },
  analyze_image: { action: 'Analyze image', running: 'Analyzing image' },
  describe_image: { action: 'Describe image', running: 'Describing image' },
  gif_info: { action: 'GIF info', running: 'Reading GIF' },
  gif_extract_frames: { action: 'GIF frames', running: 'Extracting GIF frames' },
  gif_preview: { action: 'GIF preview', running: 'Building GIF preview' },
  display_gif: { action: 'Show GIF', running: 'Showing GIF' },
  analyze_gif: { action: 'Analyze GIF', running: 'Analyzing GIF' },
  video_info: { action: 'Video info', running: 'Probing video' },
  video_extract_frames: { action: 'Video frames', running: 'Extracting video frames' },
  video_extract_audio: { action: 'Extract audio', running: 'Extracting audio' },
  video_preview: { action: 'Video preview', running: 'Building video preview' },
  display_video: { action: 'Show video', running: 'Showing video' },
  video_analyze: { action: 'Analyze video', running: 'Analyzing video' },
  browser_launch: { action: 'Browser', running: 'Launching browser' },
  browser_close: { action: 'Close browser', running: 'Closing browser' },
  browser_status: { action: 'Browser status', running: 'Checking browser' },
  browser_install: { action: 'Install browser', running: 'Installing browser' },
  browser_navigate: { action: 'Navigate', running: 'Navigating' },
  browser_back: { action: 'Back', running: 'Going back' },
  browser_forward: { action: 'Forward', running: 'Going forward' },
  browser_reload: { action: 'Reload', running: 'Reloading' },
  browser_stop: { action: 'Stop', running: 'Stopping load' },
  browser_scroll: { action: 'Scroll', running: 'Scrolling' },
  browser_wait: { action: 'Wait', running: 'Waiting' },
  browser_wait_for: { action: 'Wait for', running: 'Waiting' },
  browser_search: { action: 'Web search', running: 'Searching' },
  browser_search_google: { action: 'Google', running: 'Searching Google' },
  browser_search_bing: { action: 'Bing', running: 'Searching Bing' },
  browser_search_duckduckgo: { action: 'DuckDuckGo', running: 'Searching DuckDuckGo' },
  browser_search_next: { action: 'Next results', running: 'Loading next results' },
  browser_search_prev: { action: 'Previous results', running: 'Loading previous results' },
  browser_open_result: { action: 'Open result', running: 'Opening result' },
  browser_snapshot: { action: 'Snapshot', running: 'Inspecting page' },
  browser_read_page: { action: 'Read page', running: 'Reading page' },
  browser_summarize_page: { action: 'Summarize', running: 'Summarizing page' },
  browser_get_text: { action: 'Page text', running: 'Reading text' },
  browser_get_html: { action: 'Page HTML', running: 'Reading HTML' },
  browser_get_dom: { action: 'Page DOM', running: 'Reading DOM' },
  browser_query: { action: 'Query', running: 'Querying page' },
  browser_get_attributes: { action: 'Attributes', running: 'Inspecting element' },
  browser_get_page_info: { action: 'Page info', running: 'Reading page info' },
  browser_find_text: { action: 'Find text', running: 'Finding text' },
  browser_evaluate: { action: 'Evaluate JS', running: 'Running script' },
  browser_click: { action: 'Click', running: 'Clicking' },
  browser_double_click: { action: 'Double click', running: 'Double-clicking' },
  browser_right_click: { action: 'Right click', running: 'Right-clicking' },
  browser_hover: { action: 'Hover', running: 'Hovering' },
  browser_mouse_move: { action: 'Mouse move', running: 'Moving mouse' },
  browser_drag: { action: 'Drag', running: 'Dragging' },
  browser_type: { action: 'Type', running: 'Typing' },
  browser_press_key: { action: 'Press key', running: 'Pressing key' },
  browser_select_option: { action: 'Select option', running: 'Selecting option' },
  browser_fill_form: { action: 'Fill form', running: 'Filling form' },
  browser_submit_form: { action: 'Submit form', running: 'Submitting form' },
  browser_upload_file: { action: 'Upload', running: 'Uploading file' },
  browser_download: { action: 'Download', running: 'Downloading' },
  browser_downloads: { action: 'Downloads', running: 'Listing downloads' },
  browser_screenshot: { action: 'Screenshot', running: 'Taking screenshot' },
  browser_screenshot_element: { action: 'Element shot', running: 'Capturing element' },
  browser_analyze_screenshot: { action: 'Analyze screen', running: 'Analyzing screenshot' },
  browser_tabs: { action: 'Tabs', running: 'Listing tabs' },
  browser_tab_new: { action: 'New tab', running: 'Opening tab' },
  browser_tab_switch: { action: 'Switch tab', running: 'Switching tab' },
  browser_tab_close: { action: 'Close tab', running: 'Closing tab' },
  browser_window_new: { action: 'New window', running: 'Opening window' },
  browser_window_resize: { action: 'Resize window', running: 'Resizing window' },
  browser_cookies_get: { action: 'Cookies', running: 'Reading cookies' },
  browser_cookies_set: { action: 'Set cookies', running: 'Setting cookies' },
  browser_cookies_clear: { action: 'Clear cookies', running: 'Clearing cookies' },
  browser_storage_get: { action: 'Site storage', running: 'Reading storage' },
  browser_storage_set: { action: 'Set storage', running: 'Writing storage' },
  browser_session_save: { action: 'Save session', running: 'Saving session' },
  browser_session_restore: { action: 'Restore session', running: 'Restoring session' },
  browser_clear_data: { action: 'Clear data', running: 'Clearing data' },
  browser_console: { action: 'Console', running: 'Reading console' },
  browser_errors: { action: 'Page errors', running: 'Reading errors' },
  browser_network: { action: 'Network', running: 'Reading network' },
  browser_dialogs: { action: 'Dialogs', running: 'Checking dialogs' },
  browser_handle_dialog: { action: 'Handle dialog', running: 'Handling dialog' },
  browser_verification_status: { action: 'Verification', running: 'Checking verification' },
  browser_verification_resume: { action: 'Resume browser', running: 'Resuming after verification' },
  browser_set_viewport: { action: 'Viewport', running: 'Setting viewport' },
  browser_set_user_agent: { action: 'User agent', running: 'Setting user agent' },
  browser_emulate_media: { action: 'Emulate media', running: 'Emulating media' },
  browser_performance: { action: 'Performance', running: 'Reading performance' },
  browser_restart: { action: 'Restart browser', running: 'Restarting browser' },
  browser_get_info: { action: 'Browser info', running: 'Reading browser info' },
  browser_set_zoom: { action: 'Zoom', running: 'Setting zoom' },
  browser_wait_for_load: { action: 'Wait for load', running: 'Waiting for load' },
  browser_open: { action: 'Open URL', running: 'Opening URL' },
  browser_go_to_url: { action: 'Go to URL', running: 'Navigating' },
  browser_get_url: { action: 'Page URL', running: 'Reading URL' },
  browser_get_title: { action: 'Page title', running: 'Reading title' },
  browser_get_history: { action: 'History', running: 'Reading history' },
  browser_move_mouse: { action: 'Mouse move', running: 'Moving mouse' },
  browser_drag_and_drop: { action: 'Drag and drop', running: 'Dragging and dropping' },
  browser_scroll_to_element: { action: 'Scroll to element', running: 'Scrolling to element' },
  browser_key_combination: { action: 'Key combo', running: 'Pressing keys' },
  browser_clear_input: { action: 'Clear input', running: 'Clearing input' },
  browser_focus: { action: 'Focus', running: 'Focusing element' },
  browser_blur: { action: 'Blur', running: 'Removing focus' },
  browser_get_page_text: { action: 'Page text', running: 'Reading text' },
  browser_get_page_html: { action: 'Page HTML', running: 'Reading HTML' },
  browser_get_accessibility_tree: { action: 'AX tree', running: 'Reading accessibility tree' },
  browser_find_element: { action: 'Find element', running: 'Finding element' },
  browser_get_element_info: { action: 'Element info', running: 'Inspecting element' },
  browser_get_element_attributes: { action: 'Attributes', running: 'Inspecting element' },
  browser_get_links: { action: 'Links', running: 'Listing links' },
  browser_get_images: { action: 'Images', running: 'Listing images' },
  browser_get_tables: { action: 'Tables', running: 'Listing tables' },
  browser_get_metadata: { action: 'Metadata', running: 'Reading metadata' },
  browser_extract_data: { action: 'Extract data', running: 'Extracting data' },
  browser_extract_structured_data: { action: 'Structured data', running: 'Extracting structured data' },
  browser_get_search_results: { action: 'Search results', running: 'Searching' },
  browser_extract_search_links: { action: 'Search links', running: 'Extracting search links' },
  browser_next_results_page: { action: 'Next results', running: 'Loading next results' },
  browser_prev_results_page: { action: 'Previous results', running: 'Loading previous results' },
  browser_open_search_result: { action: 'Open result', running: 'Opening result' },
  browser_check_checkbox: { action: 'Check', running: 'Checking box' },
  browser_uncheck_checkbox: { action: 'Uncheck', running: 'Unchecking box' },
  browser_select_radio: { action: 'Select radio', running: 'Selecting radio' },
  browser_download_file: { action: 'Download', running: 'Downloading' },
  browser_get_downloads: { action: 'Downloads', running: 'Listing downloads' },
  browser_wait_for_download: { action: 'Wait download', running: 'Waiting for download' },
  browser_print_page: { action: 'Print PDF', running: 'Printing page' },
  browser_save_page: { action: 'Save page', running: 'Saving page' },
  browser_screenshot_full_page: { action: 'Full screenshot', running: 'Capturing full page' },
  browser_get_visible_elements: { action: 'Visible elements', running: 'Listing visible elements' },
  browser_inspect_visual_layout: { action: 'Visual layout', running: 'Inspecting layout' },
  browser_compare_screenshots: { action: 'Compare shots', running: 'Comparing screenshots' },
  browser_new_tab: { action: 'New tab', running: 'Opening tab' },
  browser_close_tab: { action: 'Close tab', running: 'Closing tab' },
  browser_switch_tab: { action: 'Switch tab', running: 'Switching tab' },
  browser_list_tabs: { action: 'Tabs', running: 'Listing tabs' },
  browser_duplicate_tab: { action: 'Duplicate tab', running: 'Duplicating tab' },
  browser_new_window: { action: 'New window', running: 'Opening window' },
  browser_close_window: { action: 'Close window', running: 'Closing window' },
  browser_get_active_tab: { action: 'Active tab', running: 'Reading active tab' },
  browser_save_session: { action: 'Save session', running: 'Saving session' },
  browser_restore_session: { action: 'Restore session', running: 'Restoring session' },
  browser_clear_session: { action: 'Clear session', running: 'Clearing session' },
  browser_get_cookies: { action: 'Cookies', running: 'Reading cookies' },
  browser_set_cookie: { action: 'Set cookie', running: 'Setting cookie' },
  browser_clear_cookies: { action: 'Clear cookies', running: 'Clearing cookies' },
  browser_get_local_storage: { action: 'Local storage', running: 'Reading local storage' },
  browser_get_session_storage: { action: 'Session storage', running: 'Reading session storage' },
  browser_wait_for_element: { action: 'Wait for element', running: 'Waiting for element' },
  browser_wait_for_text: { action: 'Wait for text', running: 'Waiting for text' },
  browser_wait_for_navigation: { action: 'Wait navigation', running: 'Waiting for navigation' },
  browser_wait_for_popup: { action: 'Wait popup', running: 'Waiting for popup' },
  browser_accept_dialog: { action: 'Accept dialog', running: 'Accepting dialog' },
  browser_dismiss_dialog: { action: 'Dismiss dialog', running: 'Dismissing dialog' },
  browser_get_console_logs: { action: 'Console', running: 'Reading console' },
  browser_get_page_errors: { action: 'Page errors', running: 'Reading errors' },
  browser_get_network_requests: { action: 'Network', running: 'Reading network' },
  browser_get_page_performance: { action: 'Performance', running: 'Reading performance' },
  browser_evaluate_readonly: { action: 'Eval (read-only)', running: 'Running read-only script' },
  'tool result': { action: 'Result', running: 'Working' }
}

export type MediaMarkerType = 'image' | 'gif' | 'video' | 'audio'

export type MediaMarker = {
  type: MediaMarkerType
  path: string
  title?: string
  alt?: string
  caption?: string
}

export const MEDIA_MARKER_PREFIX = '@@KS_MEDIA@@'

const MEDIA_MARKER_TYPES = new Set<MediaMarkerType>(['image', 'gif', 'video', 'audio'])

export function parseMediaMarkers(output?: string): { markers: MediaMarker[]; text: string } {
  if (!output) return { markers: [], text: output ?? '' }
  if (!output.includes(MEDIA_MARKER_PREFIX)) return { markers: [], text: output }
  const markers: MediaMarker[] = []
  const kept: string[] = []
  let stripped = false
  for (const line of output.split('\n')) {
    const trimmed = line.replace(/\r$/, '').trimStart()
    if (!trimmed.startsWith(MEDIA_MARKER_PREFIX)) {
      kept.push(line)
      continue
    }
    stripped = true
    try {
      const parsed = JSON.parse(trimmed.slice(MEDIA_MARKER_PREFIX.length)) as Record<string, unknown>
      const type = typeof parsed.type === 'string' ? (parsed.type as MediaMarkerType) : null
      const path = typeof parsed.path === 'string' ? parsed.path : ''
      if (type && MEDIA_MARKER_TYPES.has(type) && path) {
        markers.push({
          type,
          path,
          title: typeof parsed.title === 'string' ? parsed.title : undefined,
          alt: typeof parsed.alt === 'string' ? parsed.alt : undefined,
          caption: typeof parsed.caption === 'string' ? parsed.caption : undefined
        })
      }
    } catch {
      // Malformed marker lines are still hidden from the raw output view.
    }
  }
  if (!stripped) return { markers: [], text: output }
  return { markers, text: kept.join('\n').replace(/[\r\n]+$/, '') }
}

export function toolLabel(name: string, running = false): string {
  const meta = TOOL_META[name]
  return running ? meta?.running ?? name : meta?.action ?? name
}

export function parseToolArgs(raw?: string): Record<string, unknown> {
  if (!raw) return {}
  try {
    const value = JSON.parse(raw)
    return value && typeof value === 'object' && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : {}
  } catch {
    return {}
  }
}

export function argsString(args: Record<string, unknown>, key: string): string {
  const value = args[key]
  return typeof value === 'string' ? value.trim() : ''
}

export function baseName(file: string): string {
  const parts = file.replace(/\\/g, '/').split('/').filter(Boolean)
  return parts[parts.length - 1] ?? file
}

function trimRoot(rootPath: string): string {
  return rootPath.replace(/\\/g, '/').replace(/\/+$/, '')
}

export function absolutePath(rootPath: string, file: string): string {
  const root = trimRoot(rootPath)
  const clean = file.replace(/\\/g, '/').replace(/^\.\/+/, '').replace(/^\/+/, '')
  if (!clean || clean === '.') return root || '/'
  if (root && clean.startsWith(`${root}/`)) return clean
  if (!root) return `/${clean}`
  return `${root}/${clean}`
}

function displayPath(file: string, rootPath?: string): string {
  const clean = file.replace(/\\/g, '/').replace(/^\.\/+/, '')
  if (!clean || clean === '.') return rootPath ? trimRoot(rootPath) || '/' : '/'
  if (rootPath) return absolutePath(rootPath, clean)
  return clean.startsWith('/') ? clean : `/${clean}`
}

export function shortenPath(path: string, max = 72): string {
  if (path.length <= max) return path
  const head = Math.max(12, Math.ceil((max - 3) * 0.38))
  const tail = max - 3 - head
  return `${path.slice(0, head)}...${path.slice(-tail)}`
}

// True when a browser target looks like a credential/secret field; its
// typed or filled value must never be previewed in the UI.
function targetLooksSensitive(args: Record<string, unknown>): boolean {
  const hay = [argsString(args, 'selector'), argsString(args, 'label'), argsString(args, 'name'), argsString(args, 'placeholder'), argsString(args, 'role')]
    .join(' ')
    .toLowerCase()
  return /pass|pwd|token|secret|otp|pin|code|card|cvc|cvv|ssn|api[-_ ]?key|auth/.test(hay)
}

export function describeTool(
  name: string,
  args: Record<string, unknown>,
  rootPath?: string
): { primary: string; detail: string } {
  const rawPath = argsString(args, 'path')
  const path = rawPath ? displayPath(rawPath, rootPath) : ''
  switch (name) {
    case 'run_shell':
      return { primary: argsString(args, 'command'), detail: '' }
    case 'webfetch':
      return { primary: argsString(args, 'url'), detail: '' }
    case 'preview_app': {
      const action = argsString(args, 'action') || 'start'
      if (action === 'screenshot' || action === 'capture') {
        const device = argsString(args, 'device') || 'desktop'
        const width = args.width === undefined ? '' : String(args.width)
        const height = args.height === undefined ? '' : String(args.height)
        const size = device === 'custom' && width && height ? `${width}×${height}` : device
        const detail = [
          size,
          argsString(args, 'url'),
          args.full_page === true ? 'full page' : '',
          args.analyze === true ? 'analyze' : ''
        ]
          .filter(Boolean)
          .join(' · ')
        return { primary: args.analyze === true ? 'Analyze preview' : 'Capture preview', detail }
      }
      const port = args.port === undefined ? '' : String(args.port)
      return {
        primary: action === 'stop' ? 'Stop preview' : action === 'status' ? 'Preview status' : 'Start preview',
        detail: [port ? `port ${port}` : '', argsString(args, 'cwd')].filter(Boolean).join(' · ')
      }
    }
    case 'open_preview': {
      const port = args.port === undefined ? '' : String(args.port)
      return { primary: 'Open preview', detail: port ? `port ${port}` : '' }
    }
    case 'android_preview': {
      const action = argsString(args, 'action') || 'auto'
      const detail = [
        argsString(args, 'module'),
        argsString(args, 'package'),
        argsString(args, 'type'),
        args.x !== undefined && args.y !== undefined ? `(${args.x}, ${args.y})` : ''
      ]
        .filter(Boolean)
        .join(' · ')
      return { primary: action === 'auto' ? 'Android preview' : `Android ${action}`, detail }
    }
    case 'android_apps': {
      const action = argsString(args, 'action') || 'list'
      const detail = [
        argsString(args, 'package'),
        argsString(args, 'module'),
        argsString(args, 'apk'),
        argsString(args, 'uri'),
        argsString(args, 'filter')
      ]
        .filter(Boolean)
        .join(' · ')
      return { primary: `Apps ${action}`, detail }
    }
    case 'android_screen': {
      const action = argsString(args, 'action') || 'screenshot'
      const detail = [
        action === 'screenshot' || action === 'capture' || action === 'analyze'
          ? argsString(args, 'output_dir')
          : '',
        args.analyze === true && action !== 'analyze' ? 'analyze' : '',
        argsString(args, 'prompt'),
        action === 'rotate' && args.rotation !== undefined ? `rotation ${String(args.rotation)}` : ''
      ]
        .filter(Boolean)
        .join(' · ')
      return { primary: `Screen ${action}`, detail }
    }
    case 'android_input': {
      const action = argsString(args, 'action') || 'tap'
      const coords =
        args.x !== undefined && args.y !== undefined
          ? `(${String(args.x)}, ${String(args.y)})`
          : ''
      const target =
        args.x2 !== undefined && args.y2 !== undefined
          ? `${coords} → (${String(args.x2)}, ${String(args.y2)})`
          : coords
      const text = argsString(args, 'text')
      const detail = [
        target,
        argsString(args, 'direction'),
        argsString(args, 'key'),
        text ? (text.length > 48 ? `${text.slice(0, 48)}…` : text) : '',
        action === 'rotate' && args.rotation !== undefined ? `rotation ${String(args.rotation)}` : ''
      ]
        .filter(Boolean)
        .join(' · ')
      return { primary: `Input ${action}`, detail }
    }
    case 'android_ui': {
      const action = argsString(args, 'action') || 'dump'
      const selector = [
        argsString(args, 'resource_id'),
        argsString(args, 'content_desc'),
        argsString(args, 'text'),
        argsString(args, 'text_contains'),
        argsString(args, 'class'),
        argsString(args, 'package'),
        argsString(args, 'value') || argsString(args, 'input_text')
      ]
        .filter(Boolean)
        .join(' · ')
      return { primary: `UI ${action}`, detail: selector }
    }
    case 'android_logs': {
      const action = argsString(args, 'action') || 'logcat'
      const detail = [
        argsString(args, 'package'),
        argsString(args, 'level') || argsString(args, 'min_level'),
        argsString(args, 'tag'),
        argsString(args, 'grep') || argsString(args, 'regex')
      ]
        .filter(Boolean)
        .join(' · ')
      return { primary: `Logs ${action}`, detail }
    }
    case 'android_device': {
      const action = argsString(args, 'action') || 'info'
      const detail = [
        argsString(args, 'package'),
        argsString(args, 'permission'),
        argsString(args, 'state'),
        argsString(args, 'panel'),
        argsString(args, 'step'),
        args.rotation !== undefined ? `rotation ${String(args.rotation)}` : '',
        args.auto === true ? 'auto-rotate on' : args.auto === false ? 'auto-rotate off' : '',
        argsString(args, 'button') || argsString(args, 'button_id')
      ]
        .filter(Boolean)
        .join(' · ')
      return { primary: `Device ${action}`, detail }
    }
    case 'android_test': {
      const steps = Array.isArray(args.steps) ? args.steps : []
      const title = argsString(args, 'title')
      const detail = [
        argsString(args, 'package'),
        steps.length ? `${steps.length} step${steps.length === 1 ? '' : 's'}` : '',
        args.continue_on_failure === true ? 'continue on failure' : '',
        args.detect_bugs === false ? 'no bug detection' : ''
      ]
        .filter(Boolean)
        .join(' · ')
      return { primary: title || 'Android test flow', detail }
    }
    case 'grep':
    case 'glob':
      return { primary: argsString(args, 'pattern'), detail: path || displayPath('.', rootPath) }
    case 'find_files':
      return { primary: argsString(args, 'query'), detail: path || displayPath('.', rootPath) }
    case 'read_multiple_files': {
      const paths = Array.isArray(args.paths)
        ? args.paths.filter((value): value is string => typeof value === 'string' && value.trim().length > 0)
        : []
      if (!paths.length) return { primary: '', detail: '' }
      return {
        primary: `${paths.length} file${paths.length === 1 ? '' : 's'}`,
        detail: paths.map((file) => displayPath(file, rootPath)).join(', ')
      }
    }
    case 'tree':
      return {
        primary: path === '/' || (rootPath && path === trimRoot(rootPath)) ? 'project root' : baseName(path),
        detail: path || displayPath('.', rootPath)
      }
    case 'move_file':
    case 'copy_file': {
      const rawFrom = argsString(args, 'from')
      const rawTo = argsString(args, 'to')
      if (!rawFrom && !rawTo) return { primary: '', detail: '' }
      const from = displayPath(rawFrom, rootPath)
      const to = rawTo ? displayPath(rawTo, rootPath) : ''
      return { primary: baseName(from), detail: to ? `${from} → ${to}` : from }
    }
    case 'git_commit':
      return { primary: argsString(args, 'message'), detail: '' }
    case 'git_branch':
      return {
        primary: argsString(args, 'name') || argsString(args, 'action') || 'list',
        detail: 'branch'
      }
    case 'git_push':
    case 'git_pull':
      return {
        primary: [argsString(args, 'remote'), argsString(args, 'branch')].filter(Boolean).join(' ') || 'origin',
        detail: ''
      }
    case 'delegate_task':
      return {
        primary: `${argsString(args, 'role') || 'general'} subagent`,
        detail: argsString(args, 'task')
      }
    case 'list_dir':
      return {
        primary: path === '/' || (rootPath && path === trimRoot(rootPath)) ? 'project root' : baseName(path),
        detail: path || displayPath('.', rootPath)
      }
    case 'browser_navigate':
    case 'browser_open':
    case 'browser_go_to_url':
      return { primary: argsString(args, 'url') || argsString(args, 'href'), detail: '' }
    case 'browser_search':
    case 'browser_search_google':
    case 'browser_search_bing':
    case 'browser_search_duckduckgo':
    case 'browser_get_search_results':
    case 'browser_extract_search_links': {
      const query = argsString(args, 'query') || argsString(args, 'q')
      const queries = Array.isArray(args.queries)
        ? args.queries.filter((value): value is string => typeof value === 'string' && value.trim().length > 0)
        : []
      const engine = argsString(args, 'engine') || (name === 'browser_search_bing' ? 'bing' : name === 'browser_search_duckduckgo' ? 'duckduckgo' : name === 'browser_search_google' ? 'google' : 'bing')
      return {
        primary: query || queries.join(' · '),
        detail: queries.length > 1 ? `${queries.length} queries · ${engine}` : name === 'browser_search' ? engine : ''
      }
    }
    case 'browser_open_result':
    case 'browser_open_search_result': {
      const url = argsString(args, 'url') || argsString(args, 'href')
      if (url) return { primary: url, detail: '' }
      if (args.index !== undefined) return { primary: `result #${Number(args.index) + 1}`, detail: '' }
      return { primary: `result #${args.rank === undefined ? 1 : Number(args.rank)}`, detail: '' }
    }
    case 'browser_click':
    case 'browser_double_click':
    case 'browser_right_click':
    case 'browser_hover':
    case 'browser_get_attributes':
    case 'browser_get_element_attributes':
    case 'browser_get_element_info':
    case 'browser_find_element':
    case 'browser_check_checkbox':
    case 'browser_uncheck_checkbox':
    case 'browser_select_radio':
    case 'browser_focus':
    case 'browser_blur':
    case 'browser_clear_input':
    case 'browser_scroll_to_element':
    case 'browser_screenshot_element': {
      const primary = argsString(args, 'selector') || argsString(args, 'text') || argsString(args, 'label') || argsString(args, 'name') || argsString(args, 'role')
      if (!primary && args.x !== undefined && args.y !== undefined) return { primary: `(${args.x}, ${args.y})`, detail: '' }
      return { primary, detail: argsString(args, 'selector') && argsString(args, 'text') ? argsString(args, 'text') : '' }
    }
    case 'browser_type': {
      const target = argsString(args, 'selector') || argsString(args, 'label') || argsString(args, 'placeholder') || argsString(args, 'name') || argsString(args, 'role')
      const text = argsString(args, 'text') || argsString(args, 'value')
      if (text && targetLooksSensitive(args)) {
        return { primary: target || 'focused field', detail: '••••••••' }
      }
      return { primary: target || 'focused field', detail: text ? (text.length > 48 ? `${text.slice(0, 48)}…` : text) : '' }
    }
    case 'browser_press_key':
    case 'browser_key_combination':
      return { primary: argsString(args, 'key') || argsString(args, 'combo') || argsString(args, 'combination') || argsString(args, 'keys'), detail: '' }
    case 'browser_select_option': {
      const target = argsString(args, 'selector') || argsString(args, 'label') || argsString(args, 'name')
      const value = argsString(args, 'value') || argsString(args, 'option_label') || argsString(args, 'value_label')
      return { primary: target, detail: value }
    }
    case 'browser_fill_form': {
      const fields = Array.isArray(args.fields) ? args.fields : []
      if (!fields.length) {
        const target = argsString(args, 'selector') || argsString(args, 'label') || argsString(args, 'placeholder') || argsString(args, 'name')
        return { primary: target, detail: targetLooksSensitive(args) ? '••••••••' : argsString(args, 'value') }
      }
      const labels = fields
        .map((entry) => {
          if (!entry || typeof entry !== 'object') return ''
          const field = entry as Record<string, unknown>
          return argsString(field, 'label') || argsString(field, 'name') || argsString(field, 'selector') || argsString(field, 'placeholder')
        })
        .filter(Boolean)
      return { primary: `${fields.length} field${fields.length === 1 ? '' : 's'}`, detail: labels.join(', ') }
    }
    case 'browser_submit_form':
      return { primary: argsString(args, 'form_selector') || argsString(args, 'selector') || 'form', detail: argsString(args, 'button') || argsString(args, 'button_text') }
    case 'browser_scroll':
      return { primary: argsString(args, 'direction') || (argsString(args, 'selector') || argsString(args, 'text') ? 'into view' : 'down'), detail: argsString(args, 'selector') || argsString(args, 'text') }
    case 'browser_find_text':
      return { primary: argsString(args, 'text') || argsString(args, 'query'), detail: '' }
    case 'browser_query':
      return { primary: argsString(args, 'selector') || argsString(args, 'text') || argsString(args, 'role'), detail: argsString(args, 'selector') && argsString(args, 'text') ? argsString(args, 'text') : '' }
    case 'browser_evaluate':
    case 'browser_evaluate_readonly': {
      const expression = argsString(args, 'expression') || argsString(args, 'script')
      if (/token|password|passwd|secret|cookie|authorization/i.test(expression)) {
        return { primary: '••••••••', detail: '' }
      }
      const compact = expression.replace(/\s+/g, ' ')
      return { primary: compact.length > 80 ? `${compact.slice(0, 80)}…` : compact, detail: '' }
    }
    case 'browser_upload_file': {
      const list = Array.isArray(args.paths)
        ? args.paths.filter((value): value is string => typeof value === 'string')
        : Array.isArray(args.files)
          ? args.files.filter((value): value is string => typeof value === 'string')
          : [argsString(args, 'path') || argsString(args, 'file')].filter(Boolean)
      return { primary: list.map((file) => baseName(file)).join(', '), detail: argsString(args, 'selector') || argsString(args, 'label') || argsString(args, 'name') }
    }
    case 'browser_download':
    case 'browser_download_file':
      return {
        primary: argsString(args, 'url') || argsString(args, 'href') || argsString(args, 'selector') || argsString(args, 'text') || argsString(args, 'filename') || 'download',
        detail: argsString(args, 'path') || argsString(args, 'filename')
      }
    case 'browser_tab_new':
    case 'browser_window_new':
    case 'browser_new_tab':
    case 'browser_new_window':
      return { primary: argsString(args, 'url') || 'about:blank', detail: '' }
    case 'browser_tab_switch':
    case 'browser_tab_close':
    case 'browser_switch_tab':
    case 'browser_close_tab':
    case 'browser_close_window':
      return { primary: argsString(args, 'tab_id') || (args.index !== undefined ? `tab #${String(args.index)}` : ''), detail: '' }
    case 'browser_cookies_get':
    case 'browser_cookies_clear':
    case 'browser_get_cookies':
    case 'browser_clear_cookies':
      return { primary: argsString(args, 'url') || argsString(args, 'domain') || argsString(args, 'name') || 'all cookies', detail: '' }
    case 'browser_cookies_set':
    case 'browser_set_cookie': {
      const cookies = Array.isArray(args.cookies) ? args.cookies.length : 1
      return { primary: argsString(args, 'name') || `${cookies} cookie${cookies === 1 ? '' : 's'}`, detail: argsString(args, 'domain') || argsString(args, 'url') }
    }
    case 'browser_storage_get':
    case 'browser_storage_set':
    case 'browser_get_local_storage':
    case 'browser_get_session_storage':
      return { primary: argsString(args, 'type') || (args.session ? 'session' : args.local ? 'local' : 'storage'), detail: argsString(args, 'key') || argsString(args, 'prefix') || '' }
    case 'browser_session_save':
    case 'browser_session_restore':
    case 'browser_save_session':
    case 'browser_restore_session':
    case 'browser_clear_session':
      return { primary: argsString(args, 'name') || argsString(args, 'path') || 'session', detail: '' }
    case 'browser_clear_data': {
      const types = Array.isArray(args.types)
        ? args.types.filter((value): value is string => typeof value === 'string')
        : [argsString(args, 'type') || 'all']
      return { primary: types.join(', '), detail: argsString(args, 'origin') || argsString(args, 'url') }
    }
    case 'browser_handle_dialog':
      return { primary: args.accept === false ? 'Dismiss' : 'Accept', detail: argsString(args, 'prompt_text') || argsString(args, 'text') }
    case 'browser_accept_dialog':
      return { primary: 'Accept', detail: argsString(args, 'prompt_text') || argsString(args, 'text') }
    case 'browser_dismiss_dialog':
      return { primary: 'Dismiss', detail: '' }
    case 'browser_screenshot':
    case 'browser_screenshot_full_page':
      return { primary: argsString(args, 'path') || argsString(args, 'filename') || (args.full_page || args.fullpage || name === 'browser_screenshot_full_page' ? 'full page' : 'viewport'), detail: argsString(args, 'format') || 'png' }
    case 'browser_analyze_screenshot': {
      const prompt = argsString(args, 'prompt') || argsString(args, 'question') || argsString(args, 'focus')
      const target = argsString(args, 'selector') || argsString(args, 'text') || 'viewport'
      return { primary: target, detail: prompt.length > 60 ? `${prompt.slice(0, 60)}…` : prompt }
    }
    case 'browser_set_viewport':
      return { primary: args.width !== undefined || args.height !== undefined ? `${args.width ?? '?'}×${args.height ?? '?'}` : 'viewport', detail: args.device_scale_factor !== undefined ? `${String(args.device_scale_factor)}x` : '' }
    case 'browser_set_user_agent':
      return { primary: args.reset ? 'Reset to default' : argsString(args, 'user_agent') || argsString(args, 'userAgent') || argsString(args, 'ua') || 'user agent', detail: '' }
    case 'browser_emulate_media':
      return { primary: argsString(args, 'media') || 'screen', detail: argsString(args, 'color_scheme') || argsString(args, 'reduced_motion') || '' }
    case 'browser_wait':
      return { primary: `${args.ms ?? args.milliseconds ?? 500} ms`, detail: '' }
    case 'browser_wait_for':
    case 'browser_wait_for_element':
    case 'browser_wait_for_text':
    case 'browser_wait_for_navigation':
    case 'browser_wait_for_load':
      return { primary: argsString(args, 'selector') || argsString(args, 'text') || argsString(args, 'text_gone') || argsString(args, 'url_contains') || argsString(args, 'load_state') || argsString(args, 'function') || 'condition', detail: argsString(args, 'state') || '' }
    case 'browser_mouse_move':
    case 'browser_move_mouse':
      return { primary: `(${args.x ?? 0}, ${args.y ?? 0})`, detail: '' }
    case 'browser_drag':
    case 'browser_drag_and_drop':
      return {
        primary: argsString(args, 'from_selector') || argsString(args, 'from_text') || argsString(args, 'selector') || argsString(args, 'text') || `(${args.from_x ?? 0}, ${args.from_y ?? 0})`,
        detail: argsString(args, 'to_selector') || argsString(args, 'to_text') || argsString(args, 'target_selector') || `(${args.to_x ?? 0}, ${args.to_y ?? 0})`
      }
    case 'browser_read_page':
    case 'browser_summarize_page':
    case 'browser_get_text':
    case 'browser_get_page_text':
    case 'browser_get_html':
    case 'browser_get_page_html':
    case 'browser_get_dom':
      return { primary: argsString(args, 'selector') || 'page', detail: argsString(args, 'focus') || argsString(args, 'question') || '' }
    default:
      if (!path) return { primary: '', detail: '' }
      return { primary: baseName(path), detail: path }
  }
}
