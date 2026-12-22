import Foundation
import CoreServices

// FSEventStream 监听 data_dir 与 config.toml 所在目录；白名单只放行任务文件与配置文件本身，
// 150ms 防抖后回到主线程触发刷新；data_dir 或配置路径变化时自动重绑。
final class FileWatcher {
    private var stream: FSEventStreamRef?
    private let queue = DispatchQueue(label: "local.agentboard.filewatcher")
    private var pendingWork: DispatchWorkItem?
    private var dataDir = ""
    private var configPath = ""
    private let onRelevantChange: () -> Void

    init(onRelevantChange: @escaping () -> Void) {
        self.onRelevantChange = onRelevantChange
    }

    deinit {
        stop()
    }

    /// 显式停止并等待队列排空（供应用退出前调用，避免回调与销毁并发）。
    func stop() {
        queue.sync {
            pendingWork?.cancel()
            pendingWork = nil
            stopLocked()
        }
    }

    /// 把路径规范化成真实路径，避免 /tmp → /private/tmp 这类软链导致 FSEvent 路径与白名单对不上。
    private func canonical(_ path: String) -> String {
        guard !path.isEmpty else { return "" }
        return URL(fileURLWithPath: path).resolvingSymlinksInPath().path
    }

    func update(dataDir: String, configPath: String) {
        let data = canonical(dataDir)
        let config = canonical(configPath)
        queue.sync {
            if data == self.dataDir && config == self.configPath && self.stream != nil { return }
            self.dataDir = data
            self.configPath = config
            self.rebuild()
        }
    }

    private func rebuild() {
        stopLocked()
        var paths: [String] = []
        if !dataDir.isEmpty { paths.append(dataDir) }
        let configDir = (configPath as NSString).deletingLastPathComponent
        if !configDir.isEmpty && !paths.contains(configDir) { paths.append(configDir) }
        guard !paths.isEmpty else { return }
        var context = FSEventStreamContext(version: 0, info: Unmanaged.passUnretained(self).toOpaque(),
                                           retain: nil, release: nil, copyDescription: nil)
        let callback: FSEventStreamCallback = { _, info, _, eventPaths, _, _ in
            guard let info else { return }
            let watcher = Unmanaged<FileWatcher>.fromOpaque(info).takeUnretainedValue()
            let paths = unsafeBitCast(eventPaths, to: NSArray.self) as? [String] ?? []
            watcher.handle(paths: paths)
        }
        let flags = UInt32(kFSEventStreamCreateFlagFileEvents | kFSEventStreamCreateFlagUseCFTypes |
                           kFSEventStreamCreateFlagNoDefer | kFSEventStreamCreateFlagWatchRoot)
        guard let created = FSEventStreamCreate(kCFAllocatorDefault, callback, &context, paths as CFArray,
                                                FSEventStreamEventId(kFSEventStreamEventIdSinceNow), 0.1, flags) else {
            stopLocked()
            return
        }
        stream = created
        FSEventStreamSetDispatchQueue(created, queue)
        FSEventStreamStart(created)
    }

    private func handle(paths: [String]) {
        var watchedRootEvent = false
        let relevant = paths.contains { raw in
            let p = canonical(raw)
            // 被监听的数据目录自身的事件（WatchRoot）：数据目录在启动后才被首次创建时，
            // 根事件让我们得以及时把流重绑到已存在的真实路径，否则新装机会整段收不到文件事件。
            if p == dataDir {
                watchedRootEvent = true
                return true
            }
            if p == configPath { return true }
            return WatchFilter.isRelevant(path: p, dataDir: dataDir, configPath: configPath)
        }
        guard relevant else { return }
        pendingWork?.cancel()
        let work = DispatchWorkItem { [weak self] in
            guard let self else { return }
            DispatchQueue.main.async { self.onRelevantChange() }
        }
        pendingWork = work
        queue.asyncAfter(deadline: .now() + 0.15, execute: work)
        if watchedRootEvent {
            queue.async { self.rebuild() }
        }
    }

    private func stopLocked() {
        if let s = stream {
            FSEventStreamStop(s)
            FSEventStreamInvalidate(s)
            FSEventStreamRelease(s)
            stream = nil
        }
    }
}
