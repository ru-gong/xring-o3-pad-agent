import Foundation

// The private pipe is the only route to management operations. No local management port.
struct LineBuffer {
    var maximum = 16 << 20
    private var bytes = Data()
    mutating func append(_ chunk: Data) throws -> [Data] {
        bytes.append(chunk)
        var lines = [Data]()
        while let end = bytes.firstIndex(of: 10) {
            guard bytes.distance(from: bytes.startIndex, to: end) <= maximum else { throw Problem("响应超出允许长度") }
            if end > bytes.startIndex { lines.append(bytes.prefix(upTo: end)) }
            bytes.removeSubrange(bytes.startIndex...end)
        }
        guard bytes.count <= maximum else { throw Problem("响应超出允许长度") }
        return lines
    }
}
@MainActor final class Channel {
    private var process: Process?
    private var input: FileHandle?
    private var output: FileHandle?
    private var buffer = LineBuffer()
    private var waiters = [String: CheckedContinuation<Any, Error>]()
    private var timers = [String: Task<Void, Never>]()
    private let send = DispatchQueue(label: "dev.rugong.bridge.write")
    var closed: ((String) -> Void)?
    func launch() throws {
        guard process == nil, let parent = Bundle.main.executableURL?.deletingLastPathComponent() else {
            throw Problem("核心不可用")
        }
        try spawn(parent.appendingPathComponent("bridge"), args: [], folder: Persistence.folder, fixture: false)
    }
    #if DEBUG
        func launchFixture(_ script: String, in folder: URL) throws {
            try spawn(
                URL(fileURLWithPath: "/usr/bin/python3"), args: ["-I", "-S", "-B", "-u", "-c", script],
                folder: folder, fixture: true)
        }
    #endif
    private func spawn(_ executable: URL, args: [String], folder: URL, fixture: Bool) throws {
        let child = Process()
        let read = Pipe()
        let write = Pipe()
        child.executableURL = executable
        child.arguments = args
        child.standardInput = write
        child.standardOutput = read
        child.standardError = FileHandle.nullDevice
        child.currentDirectoryURL = folder
        var env = ProcessInfo.processInfo.environment.filter {
            ["USER", "HOME", "LANG", "TMPDIR", "LOGNAME"].contains($0.key)
        }
        env["PATH"] = "/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin"
        if fixture { env = ["HOME": folder.path] }
        env["YT_BRIDGE_STATE"] = folder.appendingPathComponent("state.enc").path
        child.environment = env
        try child.run()
        process = child
        input = write.fileHandleForWriting
        output = read.fileHandleForReading
        buffer = LineBuffer()
        let handle = read.fileHandleForReading
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            while true {
                let bytes = handle.availableData
                DispatchQueue.main.async { [weak self] in
                    guard let self, self.output === handle else { return }
                    if bytes.isEmpty {
                        self.halt("连接器核心已退出。请重新启动应用。")
                        return
                    }
                    do { for line in try self.buffer.append(bytes) { try self.resolve(line) } } catch {
                        self.halt("管理通信失败，已停用远程访问。")
                    }
                }
                if bytes.isEmpty { break }
            }
        }
    }
    private func finish(_ id: String, _ result: Result<Any, Error>) {
        timers.removeValue(forKey: id)?.cancel()
        waiters.removeValue(forKey: id)?.resume(with: result)
    }
    func halt(_ reason: String) {
        try? input?.close()
        if process?.isRunning == true { process?.terminate() }
        process = nil
        input = nil
        output = nil
        for id in Array(waiters.keys) { finish(id, .failure(Problem(reason))) }
        closed?(reason)
    }
    private func resolve(_ line: Data) throws {
        guard let row = try JSONSerialization.jsonObject(with: line) as? Fields, let id = row["id"] as? String else {
            throw Problem("无法识别响应")
        }
        if let error = row["error"] as? String, !error.isEmpty {
            finish(id, .failure(Problem(error)))
        } else if let payload = row["result"] {
            finish(id, .success(payload))
        } else {
            finish(id, .failure(Problem("缺少响应结果")))
        }
    }
    @discardableResult func call(_ op: String, _ args: Fields = [:]) async throws -> Any {
        guard let input, process?.isRunning == true else { throw Problem("连接器核心未运行。") }
        let id = UUID().uuidString
        let payload = try JSONSerialization.data(withJSONObject: ["id": id, "op": op, "args": args]) + Data([10])
        return try await withCheckedThrowingContinuation { continuation in
            waiters[id] = continuation
            timers[id] = Task { [weak self] in
                do { try await Task.sleep(nanoseconds: 120_000_000_000) } catch { return }
                self?.finish(id, .failure(Problem("响应超时。请核对状态，不要重复执行。")))
            }
            send.async { [weak self] in
                do { try input.write(contentsOf: payload) } catch {
                    DispatchQueue.main.async { [weak self] in self?.halt("控制通道断开，请核对任务状态。") }
                }
            }
        }
    }
    func typed<T: Decodable>(_ type: T.Type, _ op: String, _ args: Fields = [:]) async throws -> T {
        let data = try await call(op, args)
        return try JSONDecoder().decode(type, from: JSONSerialization.data(withJSONObject: data))
    }
}
