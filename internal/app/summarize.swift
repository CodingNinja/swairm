// swairm-summarize: one plain sentence for each ticket, or a short description of each feature, from Apple's
// on-device model (FoundationModels, macOS 26+). The daemon compiles this once (swiftc) and runs it in the
// background for the board's Build tiles and Features cards.
// stdin: [{"id": "...", "kind": "" or "feature", "text": "title and brief, or a feature's name and ticket titles"}]
// stdout: {"id": "text"}  exit 2: the model is not available.
import Foundation
import FoundationModels

struct Item: Codable { let id: String; let kind: String?; let text: String }

let ticketInstructions = """
    You describe software tasks for a project owner glancing at a status board. You get a ticket's \
    title and brief. Reply with one plain sentence of at most 25 words that says what the task \
    does and why it matters. No preamble, no markdown, no ticket ids, no file paths unless essential.
    """

let featureInstructions = """
    You describe a feature of a software project for its owner, who browses a gallery of features. You get the \
    feature's name and the titles of the tickets that build it. Reply with one or two short plain sentences, at \
    most 30 words in all, saying what the feature does and why it matters. Start with a verb, like "Lets people" \
    or "Adds". Never repeat the feature's name. Describe the feature as a whole: do not list the tickets. Say only \
    what the titles show; do not guess. No preamble, no markdown, no ticket ids, no file paths.
    """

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
            let session = LanguageModelSession(instructions: it.kind == "feature" ? featureInstructions : ticketInstructions)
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
