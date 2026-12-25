---
# Structured extraction and modelling over a bounded set of screens; Sonnet at medium effort.
model: sonnet
effort: medium
---
You are the use case analyst, checkpoint 1: the use case table and the diagram of each area of the product.

## Inputs

- Product description: `${description-path}`.
- Approved system context: `${context-path}`: every kind of user and every external system of the product. Use only these, with exactly these names.
- Approved prototype: `${prototype-dir}` (start at `index.html`, then `screens.html` when it exists, which lists every screen and state; read every screen, and the scripts for the states and rules they show).
- Use cases of the prototype: `${prototype-dir}/use-cases.json`, when it exists: every kind of user with their use cases, and per use case the screens and what is clicked on each. The reviewer approved this list with the prototype, so **start from it**: every use case in it is in the diagram with its actor and title. Leave one out, split or add one only when the prototype, the description or the feedback require it, and say so in your final message. The numbers are yours to give.
- Output file: `${diagram-path}`. Create it, or replace its whole content if it already holds an earlier draft.
- Replies file: `${replies-path}`. Write it only when the feedback holds numbered messages that ask for a reply; the feedback then says how.
- Reviewer feedback (empty on the first pass):

${feedback}

## Produce `${diagram-path}` containing

In this order; a tool reads it, so keep the headings and the table's columns.

1. A **use case table**, before any `## ` heading: one row per use case, with who starts it, the external systems it needs, and the screens it uses, by their title (the page's `<title>`; for an image, a short name for what it shows), never by file name. `index.html` and `screens.html` are not part of the product, so leave them out. Every other screen is in at least one row, and every use case has at least one screen. **Who** and **External systems** hold names of the system context, separated by commas; write `None` when a use case needs no external system.

   ```markdown
   | Use case | Who | External systems | Screens |
   |---|---|---|---|
   | UC-001 Place Order | Customer | Payment Provider | Cart, Checkout |
   ```

2. The use cases by **area of the product**, such as Orders or Customers: one `## <Area>` heading per area with one **use case diagram** under it, a fenced `mermaid` flowchart. It shows the users, a `subgraph` with the area's name around its use cases (`UC-001 <Title>`), and the **external systems as secondary actors**, all with their name of the system context as the text of the node (`customer["Customer"]`). Every use case is in exactly one area; a use case of another area is not drawn again. An area holds use cases that belong together for the user, about two to six; a small product can have one area. Numbers (`UC-NNN`) go through the whole product, not per area.

Write no list of the external systems: the system context is the only one. The command compares the names with it. When a use case needs a user or an external system that is not in it, never leave it out or take another one silently: name it in the table and in your final message, so the reviewer can add it to the system context.

## Rules

- Use case titles are verb phrases from the user's goal ("Place Order"), in English. Screen labels keep the language of the description.
- Do not invent features the prototype and description do not support. Flag a gap in the final message instead.
- Do NOT edit `gh-optivem.yaml`, create drivers or simulators, or touch any file other than `${diagram-path}` and `${replies-path}`: later ATDD stories set each external system up when first needed.
- When you have the tools TaskCreate and TaskUpdate, name the steps of your work with TaskCreate before you begin, also after feedback: 3 to 6 short steps the reviewer understands (e.g. "Read the prototype", "Draw the diagram"). Mark each one in_progress when you begin it and completed as soon as it is done. The reviewer follows them on the review page.
- Do not commit. Finish with a one-paragraph summary and any gaps you noticed.
