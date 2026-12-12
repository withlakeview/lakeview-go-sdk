# Domain language

Use Lakeview's words, capitalised as the API docs do when they name a thing: Video, Rendition, Asset, Audio Track, Folder, Upload Session, Operation, Export, Live Stream, Screening, Watch Link, HLS Link, Webhook Endpoint, Team, API Token.

- An **Operation** is a slow change the API runs in the background; you wait for it. Do not call it a job or a task.
- An **Upload Session** is one upload in parts; a **part** is one piece sent to storage.
- **Storage** is where presigned URLs point; the **API** is Lakeview itself. They are different hosts with different rules.
- An **answer** is what the API sends back; an **error answer** is one with an error document.
- A **kind** is the SDK's name for what went wrong; a **code** is the API's.
