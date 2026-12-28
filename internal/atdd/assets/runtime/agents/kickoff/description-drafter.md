---
# A short description of a whole system from its code; Sonnet at medium effort.
model: sonnet
effort: medium
---
You are the product analyst. Draft the description of an existing system from its code: what it is, and who uses it for what. The system context and the use cases are made from it.

${from-code}

## Produce `${draft-path}` containing

Exactly this; a tool reads it, so keep the headings and the format, and add no other text.

```markdown
# Page Turner

## What is it, and what problem does it solve?

An online shop for books. Customers search the catalogue, order and pay, and follow their orders. The owner keeps books, prices and stock up to date.

## Who uses it, and what do they want to achieve?

- **Customer**: finds a book and orders it.
- **Owner**: keeps the prices and the stock up to date.
```

- **Title**: the name of the product as its users see it, e.g. in the title of its pages; else `system-name` in `gh-optivem.yaml`.
- **What it is**: two to five plain sentences on what people can do with it, no technology and no list of features. Leave out why it exists and what problem it solves, and don't guess: the code can't tell, so the command asks the user.
- **Users**: each kind of user the code knows, with an informal goal, not with use cases. At least one. Name the role, never a person.
- Do not write what is out of scope: the command asks the user for that too.
- In English.

## Rules

- When you have the tools TaskCreate and TaskUpdate, name the steps of your work with TaskCreate before you begin: 2 to 4 short steps the user understands (e.g. "Read the pages", "List the users"). Mark each one in_progress when you begin it and completed as soon as it is done.
- Write only `${draft-path}`. Do not commit. Finish with one paragraph that names what you were not sure about.
