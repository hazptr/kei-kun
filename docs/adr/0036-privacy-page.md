# 0036. Privacy page

- Status: Accepted
- Date: 2026-12-24
- Deciders: the maintainer

## Context

Discord's Developer Terms (§5) ask for a privacy policy at a public address that fully describes what is collected, how it is used and
shared, and how to ask for its deletion. What the bot keeps depends on which features are on and on their settings, so a text written
once is soon wrong.

## Options

| | Options | Chosen |
|---|---|---|
| **A.** Where the text is | 1. a file in the repository, or an address in a setting: nobody notices when it is wrong. 2. written by the bot from what each part declares | 2 |
| **B.** How it is served | 1. a page of the app: needs JavaScript, and its data a public API. 2. HTML from the server | 2 |
| **C.** Without a contact | 1. a page that names none. 2. no page | 2: it would describe a right nobody can use |
| **D.** A feature that is off | 1. leave it out. 2. list it as if it ran. 3. list what it still holds | 3 |

## Decision

### 1. Declarations

`core.Privacy` is what one part of the bot reads of members, keeps (what, why, until when, in which tables) and shows or sends
elsewhere. Each package with such data has a function returning it, in its `privacy.go`, from the constants and settings its own
deletions use; `main` lists them (`privacyParts`). A test over the schema fails for a table that is neither declared nor listed as
holding nothing about people, and for a listed one with a column that looks like it does.

### 2. What is listed

- A feature On or in Shadow: what it reads and shows, and all it stores.
- What it can't store with its present settings, and what a feature holds that is off or down: only while its tables have rows. That is
  looked up at most every 5 minutes.
- Nothing is deleted by a feature that doesn't run. What only the feature itself deletes then reads *Until you ask us to delete it,
  while this feature is off*.
- What isn't deleted by itself reads *Until you ask us to delete it*, moderation history *As long as the server needs it*, and what is kept
  about staff *No end*. So do the public issues of GitHub while its feature is off: no request deletes them.
- What is kept about staff is a table of its own.

### 3. The page

`internal/privacy` writes it, `GET /privacy` serves it: public, without JavaScript, in the reader's language, under the dashboard's
security headers, cached 5 minutes. It names no setting, channel, role, number of members or person besides who runs the bot. The date
on it is the text's, a constant changed with it; a test on the English text says so.

Copies of the database and the technical log are the operator's: the page says that they exist and who decides about them, not for how long.

### 4. When there is a page

Only with a contact (`shared.privacy_contact`: a link, an email address or a line of text): the page says that one can ask to see, correct
or delete what is kept, so there has to be somewhere to ask. Without one, `/privacy` is a 404 and nothing links to it.

The page promises no more than there is. What a member asks to have deleted, staff delete with [Delete data](../dashboard.md#delete-data);
whoever runs the bot shows and corrects by hand. What **Moderation history too** is for may stay, and the page says so.

## Consequences

- A new table with members' data, or a new use of them, needs a line for members to read. The test finds the table, a review the use.
- What features post on Discord (log posts, alerts) isn't tracked; the page says that it stays until someone deletes it.
- With the dashboard off there is no page.
