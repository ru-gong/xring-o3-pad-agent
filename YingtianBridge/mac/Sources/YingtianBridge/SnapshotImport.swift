import AppKit
import Foundation
import UniformTypeIdentifiers

struct SnapshotImport {
    private struct Header: Decodable {
        let schema: String
        let role: String
    }

    // Only read the file explicitly selected by the owner. The sandboxed
    // role-search helper validates the complete snapshot again on every call.
    static func service(file: URL, helper: URL) throws -> Service {
        let path = file.resolvingSymlinksInPath().standardizedFileURL.path
        let fd = open(path, O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK)
        guard fd >= 0 else { throw Problem("无法打开所选快照。") }
        let stream = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        defer { try? stream.close() }
        var info = stat()
        let maximum = 8 << 20
        guard fstat(fd, &info) == 0, info.st_mode & S_IFMT == S_IFREG, info.st_nlink == 1,
              info.st_uid == getuid(), info.st_mode & 0o022 == 0, info.st_size > 0, info.st_size <= maximum,
              path.hasSuffix(".json"), !path.contains(where: { $0.isNewline }),
              let bytes = try stream.read(upToCount: maximum + 1), bytes.count == info.st_size,
              let header = try? JSONDecoder().decode(Header.self, from: bytes),
              header.schema == "yingtian.role-snapshot/v1",
              header.role.range(of: #"^[A-Za-z0-9][A-Za-z0-9_.-]{0,95}\z"#, options: .regularExpression) != nil
        else { throw Problem("请选择本人拥有、单一链接且无他人写权限的岗位快照 JSON，最大 8 MB。") }
        var service = Service()
        service.id = "role-snapshot-" + UUID().uuidString.lowercased().prefix(8)
        service.kind = "stdio"
        service.command = helper.path
        service.args = ["-snapshot", path, "-role", header.role]
        service.rules = [Rule(tool: "snapshot_search", params: ["query", "limit"])]
        return service
    }
}

extension Dashboard {
    @discardableResult func addSnapshot(to project: String? = nil) -> String? {
        let dialog = NSOpenPanel()
        dialog.canChooseDirectories = false
        dialog.allowedContentTypes = [.json]
        dialog.prompt = "核对快照"
        guard dialog.runModal() == .OK, let url = dialog.url,
              let helper = Bundle.main.executableURL?.deletingLastPathComponent().appendingPathComponent("role-search")
        else { return nil }
        do {
            let service = try SnapshotImport.service(file: url, helper: helper)
            guard !settings.services.contains(where: {
                $0.id == service.id || ($0.command == service.command && $0.args == service.args)
            }) else { throw Problem("已配置这个快照，请直接勾选对应的服务。") }
            let index = settings.projects.firstIndex { $0.id == project }
            if project != nil && index == nil { throw Problem("项目已变化，请重新选择。") }
            let target = index.map { "绑定给项目「" + settings.projects[$0].name + "」" } ?? "暂不绑定任何项目"
            let alert = NSAlert()
            alert.messageText = "添加独立只读快照？"
            alert.informativeText = "岗位 " + service.args[3] + "\n" + service.args[1] + "\n" + target
                + "\n仅允许 snapshot_search 的 query 和 limit。请核对岗位与文件，认证应用后生效。"
            alert.addButton(withTitle: "添加到草稿")
            alert.addButton(withTitle: "取消")
            guard alert.runModal() == .alertFirstButtonReturn else { return nil }
            settings.services.append(service)
            if let index { settings.projects[index].services.append(service.id) }
            notice = "已添加只读快照草稿 · " + service.id
            return service.id
        } catch {
            self.error = error.localizedDescription
            return nil
        }
    }
}
