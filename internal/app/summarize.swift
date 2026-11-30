// swairm-summarize: one plain sentence for each ticket, from Apple's on-device model (FoundationModels, macOS 26+).
// The daemon compiles this once (swiftc) and runs it in the background for the board's Build view.
// stdin: [{"id": "...", "text": "title and brief"}]  stdout: {"id": "sentence"}  exit 2: the model is not available.
import Foundation
import FoundationModels

struct Item: Codable { let id: String; let text: String }

@main
struct Summarize {
    static func main() async {
        let model = SystemLanguageModel.default
        guard case .available = model.availability else {
            FileHandle.standardError.write("UNAVAILABLE \(model.availability)\n".data(using: .utf8)!)
            exit(2)
        }
        let input = FileHandle.standardInput.readDataToEndOfFile()
        guard let items = try? JSONDecoder().decode([Item].self, from: input) else { exit(1) }
        var out: [String: String] = [:]
        for it in items {
            let session = LanguageModelSession(instructions: """
                You describe software tasks for a project owner glancing at a status board. You get a ticket's \
                title and brief. Reply with one plain sentence of at most 25 words that says what the task \
                does and why it matters. No preamble, no markdown, no ticket ids, no file paths unless essential.
                """)
            do {
                let r = try await session.respond(to: it.text, options: GenerationOptions(temperature: 0.2))
                out[it.id] = r.content.trimmingCharacters(in: .whitespacesAndNewlines)
            } catch {
                FileHandle.standardError.write("SKIP \(it.id): \(error)\n".data(using: .utf8)!)
            }
        }
        let data = try! JSONEncoder().encode(out)
        FileHandle.standardOutput.write(data)
    }
}
