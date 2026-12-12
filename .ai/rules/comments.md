# Comments a newcomer can read

- A comment says why, in plain words a newcomer follows without opening another file. What the code does is the code's job.
- Every exported name has a doc comment that starts with the name, as godoc expects. It is the user's documentation: say what the caller gets and what they must do, not how it works inside.
- No planning references in code or comments: no issue numbers, ticket ids or decision names, and no story of how the code changed. That belongs in the commit.
- Generated code takes its comments from the spec's descriptions. To fix one, fix the spec.
