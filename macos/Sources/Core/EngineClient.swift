import Foundation
import Darwin

// 异步调用内置 Helper（AgentBoard.app/Contents/Helpers/agentboard app-api）。
// 只信 bundle 内 Helper 或测试用 AGENTBOARD_BIN，绝不静默回退 ~/.local/bin/agentboard。
// 全部管道读写与关闭统一由单条串行 ioQueue + 非阻塞 DispatchSource 驱动，杜绝跨线程 close/read fd 复用竞态与 64 KiB 互锁。

private struct APIEnvelope<T: Decodable>: Decodable {
    let ok: Bool
    let data: T?
    let code: String?
    let message: String?
    let hint: String?
}

private final class ProcessRunCoordinator {
    private let lock = NSLock()
    private var finished = false
    private var timedOut = false
    private var exited = false
    private var killerWork: DispatchWorkItem?

    func scheduleKiller(_ work: DispatchWorkItem) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        if exited || finished { return false }
        killerWork = work
        return true
    }

    func markTimedOut() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        if exited || finished { return false }
        timedOut = true
        killerWork = nil
        return true
    }

    func markExited() -> DispatchWorkItem? {
        lock.lock()
        defer { lock.unlock() }
        exited = true
        let w = killerWork
        killerWork = nil
        return w
    }

    func isExited() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return exited
    }

    func isTimedOut() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return timedOut
    }

    func claimFinish() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        if finished { return false }
        finished = true
        return true
    }
}

final class EngineClient {
    let binaryURL: URL?
    let timeout: TimeInterval

    static func defaultBinary() -> URL? {
        if let override = ProcessInfo.processInfo.environment["AGENTBOARD_BIN"], !override.isEmpty {
            return URL(fileURLWithPath: override)
        }
        let fm = FileManager.default
        let bundleHelper = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/agentboard")
        if fm.isExecutableFile(atPath: bundleHelper.path) { return bundleHelper }
        return nil
    }

    init(binaryURL: URL? = EngineClient.defaultBinary(), timeout: TimeInterval = 10) {
        signal(SIGPIPE, SIG_IGN)
        self.binaryURL = binaryURL
        self.timeout = timeout
    }

    func request<T: Decodable>(op: String, params: [String: Any] = [:], as type: T.Type = T.self) async throws -> T {
        var payload: [String: Any] = ["op": op]
        if !params.isEmpty { payload["params"] = params }
        let input: Data
        do {
            input = try JSONSerialization.data(withJSONObject: payload, options: [])
        } catch {
            throw AppError(code: "INVALID_ARGUMENTS", message: "请求无法序列化：\(error.localizedDescription)", hint: nil)
        }
        let output: Data = try await withCheckedThrowingContinuation { continuation in
            self.run(input: input, timeout: self.timeout) { result in
                switch result {
                case .success(let data):
                    continuation.resume(returning: data)
                case .failure(let error):
                    continuation.resume(throwing: error)
                }
            }
        }
        let envelope: APIEnvelope<T>
        do {
            envelope = try JSONDecoder().decode(APIEnvelope<T>.self, from: output)
        } catch {
            let text = String(data: output, encoding: .utf8)?.prefix(200) ?? ""
            throw AppError(code: "BAD_RESPONSE", message: "引擎响应无法解析：\(text)", hint: nil)
        }
        if !envelope.ok {
            throw AppError(code: envelope.code ?? "UNKNOWN", message: envelope.message ?? "引擎返回失败", hint: envelope.hint)
        }
        guard let data = envelope.data else {
            throw AppError(code: "BAD_RESPONSE", message: "引擎响应缺少 data", hint: nil)
        }
        return data
    }

    private static func setNonBlocking(_ fd: Int32) {
        let flags = fcntl(fd, F_GETFL, 0)
        if flags >= 0 {
            _ = fcntl(fd, F_SETFL, flags | O_NONBLOCK)
        }
    }

    private func run(input: Data, timeout: TimeInterval, completion: @escaping (Result<Data, AppError>) -> Void) {
        guard let binaryURL else {
            completion(.failure(AppError(code: "HELPER_MISSING", message: "找不到内置引擎 Helper，请重新运行 macos/build.sh", hint: nil)))
            return
        }
        guard FileManager.default.isExecutableFile(atPath: binaryURL.path) else {
            completion(.failure(AppError(code: "HELPER_MISSING", message: "内置引擎不可执行：\(binaryURL.path)", hint: nil)))
            return
        }
        let process = Process()
        process.executableURL = binaryURL
        process.arguments = ["app-api"]
        let inPipe = Pipe()
        let outPipe = Pipe()
        let errPipe = Pipe()
        process.standardInput = inPipe
        process.standardOutput = outPipe
        process.standardError = errPipe

        // 仅在单一串行队列 ioQueue 上操作全部 DispatchSource 与 close，杜绝跨线程 fd 复用竞态。
        let ioQueue = DispatchQueue(label: "local.agentboard.engine.io")
        let state = ProcessRunCoordinator()
        var outData = Data()
        var errData = Data()
        var writeOffset = 0
        var outClosed = false
        var errClosed = false
        var inClosed = false
        var didExit = false
        var exitStatus: Int32 = 0
        var outSource: DispatchSourceRead?
        var errSource: DispatchSourceRead?
        var inSource: DispatchSourceWrite?

        let finish: (Result<Data, AppError>) -> Void = { result in
            guard state.claimFinish() else { return }
            completion(result)
        }

        let cancelAllSources: () -> Void = {
            if let s = inSource { s.cancel(); inSource = nil }
            if let s = outSource { s.cancel(); outSource = nil }
            if let s = errSource { s.cancel(); errSource = nil }
        }

        let maybeComplete: () -> Void = {
            guard didExit, outClosed, errClosed, !state.isTimedOut() else { return }
            if exitStatus != 0 {
                if let obj = try? JSONSerialization.jsonObject(with: outData) as? [String: Any],
                   let code = obj["code"] as? String, let message = obj["message"] as? String {
                    finish(.failure(AppError(code: code, message: message, hint: obj["hint"] as? String)))
                    return
                }
                let errText = String(data: errData, encoding: .utf8)?
                    .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                let suffix = errText.isEmpty ? "" : "：\(errText.prefix(200))"
                finish(.failure(AppError(code: "ENGINE_FAILED", message: "引擎异常退出（\(exitStatus)）\(suffix)", hint: nil)))
                return
            }
            finish(.success(outData))
        }

        let closeIn: () -> Void = {
            guard !inClosed else { return }
            inClosed = true
            try? inPipe.fileHandleForWriting.close()
        }

        let drainRead: (Int32, inout Data) -> Bool = { fd, buffer in
            var chunk = [UInt8](repeating: 0, count: 16384)
            while true {
                let n = read(fd, &chunk, chunk.count)
                if n > 0 {
                    buffer.append(contentsOf: chunk[0..<n])
                } else if n == 0 {
                    return true // EOF
                } else if errno == EAGAIN || errno == EWOULDBLOCK {
                    return false
                } else if errno == EINTR {
                    continue
                } else {
                    return true // 读出错视为结束
                }
            }
        }

        process.terminationHandler = { proc in
            let work = state.markExited()
            work?.cancel()
            ioQueue.async {
                didExit = true
                exitStatus = proc.terminationStatus
                if state.isTimedOut() {
                    cancelAllSources()
                    finish(.failure(AppError(code: "TIMEOUT", message: "引擎调用超时（\(Int(timeout)) 秒）", hint: nil)))
                    return
                }
                maybeComplete()
            }
        }

        do {
            try process.run()
        } catch {
            try? inPipe.fileHandleForWriting.close()
            try? outPipe.fileHandleForReading.close()
            try? errPipe.fileHandleForReading.close()
            finish(.failure(AppError(code: "ENGINE_START_FAILED", message: "启动引擎失败：\(error.localizedDescription)", hint: nil)))
            return
        }

        // 启动后在 state 锁内登记超时计时器；若进程已瞬退则跳过调度，不滞留闭包。
        let killer = DispatchWorkItem {
            guard state.markTimedOut() else { return }
            ioQueue.async {
                cancelAllSources()
                closeIn()
                if process.isRunning {
                    process.terminate()
                    let pid = process.processIdentifier
                    DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + 0.5) {
                        if !state.isExited() && pid > 0 {
                            kill(pid, SIGKILL)
                        }
                    }
                }
                finish(.failure(AppError(code: "TIMEOUT", message: "引擎调用超时（\(Int(timeout)) 秒）", hint: nil)))
            }
        }
        if state.scheduleKiller(killer) {
            DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + timeout, execute: killer)
        }

        ioQueue.async {
            // 配置读 stdout
            let outFD = outPipe.fileHandleForReading.fileDescriptor
            EngineClient.setNonBlocking(outFD)
            let os = DispatchSource.makeReadSource(fileDescriptor: outFD, queue: ioQueue)
            os.setEventHandler {
                if drainRead(outFD, &outData) {
                    os.cancel()
                }
            }
            os.setCancelHandler {
                if !outClosed {
                    outClosed = true
                    try? outPipe.fileHandleForReading.close()
                    maybeComplete()
                }
            }
            outSource = os
            os.resume()

            // 配置读 stderr
            let errFD = errPipe.fileHandleForReading.fileDescriptor
            EngineClient.setNonBlocking(errFD)
            let es = DispatchSource.makeReadSource(fileDescriptor: errFD, queue: ioQueue)
            es.setEventHandler {
                if drainRead(errFD, &errData) {
                    es.cancel()
                }
            }
            es.setCancelHandler {
                if !errClosed {
                    errClosed = true
                    try? errPipe.fileHandleForReading.close()
                    maybeComplete()
                }
            }
            errSource = es
            es.resume()

            // 配置写 stdin
            if input.isEmpty {
                closeIn()
            } else {
                let inFD = inPipe.fileHandleForWriting.fileDescriptor
                EngineClient.setNonBlocking(inFD)
                let ws = DispatchSource.makeWriteSource(fileDescriptor: inFD, queue: ioQueue)
                ws.setEventHandler {
                    input.withUnsafeBytes { raw in
                        guard let base = raw.baseAddress?.assumingMemoryBound(to: UInt8.self) else {
                            ws.cancel()
                            return
                        }
                        while writeOffset < input.count {
                            let n = write(inFD, base.advanced(by: writeOffset), input.count - writeOffset)
                            if n > 0 {
                                writeOffset += n
                            } else if errno == EAGAIN || errno == EWOULDBLOCK {
                                return
                            } else if errno == EINTR {
                                continue
                            } else {
                                ws.cancel()
                                return
                            }
                        }
                        ws.cancel()
                    }
                }
                ws.setCancelHandler {
                    closeIn()
                }
                inSource = ws
                ws.resume()
            }
        }
    }
}
