# Pharmaceutical Serialization System

Gives every medicine pack of a batch its own code, takes the results of the packaging line, builds cases and pallets, records shipments, and accounts for every single code. It suits a small manufacturer or contract packer that has to keep the site records of its serial numbers and wants to see where each pack is.

**Status:** version 1, checked with Go version 1.27.5 on 22 December 2026. The check built the program, ran unit tests, went through a scripted production over HTTP (three batches from the serial numbers to the shipment, with returns, a block, and wrong scans that must be refused), stopped the program without warning and started it again. The unit tests compare the code words and the module placement of the Data Matrix with the example of the standard, and issue and scan 20,000 codes. File uploads were tested with real files. The printed codes were not read with a scanner, and no printer, camera or national system was connected. The program has not been used in production.

## Features

- Products with GTIN (check digit is verified), national number, packs per case and cases per pallet
- Batches with lot and expiry date, which cannot change once codes exist
- Random serial numbers of 8 to 20 characters from a cryptographic source, unique for each product for ever, without the characters I, O, 0 and 1
- Serial numbers from the owner of the licence or an authority can be received as a file instead
- Codes must be given to a printer before they can be downloaded or scanned
- GS1 Data Matrix for each pack as SVG and PNG, with product number, expiry, lot, serial number and national number
- Results of the line by file, by hand scanner or through the API: good or rejected
- Cases and pallets with their own number (SSCC), partial cases, taking packs out, unpacking
- Batch closes only when every code is accounted for; release by a second person; block for complaints and recalls
- Shipments by scanning a pallet, a case or a loose pack, only from released batches with enough remaining life
- Samples, returns, destruction and loss with a reason, and the whole life of each pack on one page
- Check of a pack with a clear answer, and alerts for unknown codes, codes seen twice, wrong lot or expiry, and codes that are not active
- Shows where the packs of a batch went, by delivery note and partner
- Reconciliation of all batches with CSV export, and event files in the structure of GS1 EPCIS 2.0 (JSON)

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

You need Go 1.24 or later. There are no other dependencies.

```
go run .
```

Open http://127.0.0.1:8087. On the first start, the console prints a setup code for creating the administrator.

| Variable | Default | Purpose |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8087` | Address to listen on. Use `0.0.0.0:8087` to reach it from other computers |
| `DATA_DIR` | `data` | Folder for the records |
| `TLS_CERT`, `TLS_KEY` | empty | Certificate files for HTTPS |
| `COOKIE_SECURE` | empty | Set to `true` behind an HTTPS proxy |

## Set-up

1. Under **Settings**, enter the name of the site, its location number (GLN), the GS1 company prefix and the length of new serial numbers.
2. Add the **Products** and the **Partners**.
3. Add a **Batch**, issue its codes, and give the code order to a printer. Download the list or fetch it through the API.
4. Enter the results of the line: good packs and rejected packs.
5. Pack cases and pallets, make unused codes void, close the batch, and let another person release it.
6. Start a **Shipment**, scan what leaves, and ship.

A hand scanner that types like a keyboard is enough for all pages. Set it to send the group separator. If it drops the separator, the program still finds the pack by comparing with the lots on file.

## Rules and formulas

- **Code on the pack:** (01) GTIN, (17) expiry, (10) lot, (21) serial number and, where set, (710) to (716) with the national number.
- **Check digit** of GTIN, GLN and SSCC: digits weighted 3, 1, 3 from the right, filled up to the next ten.
- **SSCC** = first digit from the settings + company prefix + running number + check digit. A number is not used again after unpacking.
- **Chance to guess a code** = codes of the product ÷ 32 to the power of the number of characters.
- **Reconciliation:** codes = open + rejected + void + good. Good = in stock + shipped + samples + returned + destroyed + missing.
- **Yield** = good ÷ (good + rejected) × 100.
- **Lists of codes** are taken as a whole or not at all. The message names the wrong line.
- **A code scanned as good twice** is refused and raises an alert, because two packs may carry it.
- **A case** holds packs of one batch. **A pallet** can hold cases of several batches.
- **Shipping** checks each batch again: released, not blocked, enough remaining life.
- **Returned packs** wait until the serialization manager puts them back in stock or has them destroyed.
- **Event files** leave out codes that never became a pack.

The rules for serial numbers, the data on the pack, reporting and keeping of records are set by the medicines law of each market, for example the EU delegated regulation 2016/161 or the United States DSCSA. Verify the settings with the authority or the national verification organisation. This program is not certified, and using it does not make a site compliant.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Check a pack | `/verify` | Viewer |
| Scan packs | `/scan` | Line operator |
| Batches | `/batches` | Viewer |
| Packs | `/packs` | Viewer |
| Cases and pallets | `/containers` | Viewer |
| Shipments | `/shipments` | Viewer |
| Alerts | `/alerts` | Viewer |
| Reconciliation | `/reports/reconciliation` | Viewer |
| Products | `/products` | Viewer |
| Partners | `/partners` | Viewer |
| Settings | `/settings` | Serialization manager |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
| --- | --- |
| Viewer | Read everything except code lists, and check packs |
| Line operator | Also download codes given to a printer, scan good and rejected packs, samples and returns, pack cases and pallets, and pick shipments |
| Serialization manager | Also manage products, partners, batches and codes, close, release and block batches, ship, decide on returns, record destroyed and missing packs, close alerts, and change settings |
| Administrator | Also manage users, API tokens, the audit trail and backups |

## API

An administrator creates tokens under "API tokens". A line computer needs the role Line operator.

    curl -H "Authorization: Bearer TOKEN" http://127.0.0.1:8087/api/v1/orders/1/codes

    curl -X POST http://127.0.0.1:8087/api/v1/batches/1/scans -H "Authorization: Bearer TOKEN" \
      -d '{"result":"good","codes":["(01)04006381333931(17)291231(10)L-21(21)SN0001"]}'

    curl -X POST http://127.0.0.1:8087/api/v1/cases -H "Authorization: Bearer TOKEN" \
      -d '{"codes":["(01)04006381333931(17)291231(10)L-21(21)SN0001"]}'

    curl -X POST http://127.0.0.1:8087/api/v1/verify -H "Authorization: Bearer TOKEN" \
      -d '{"code":"(01)04006381333931(17)291231(10)L-21(21)SN0001"}'

    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8087/api/v1/batches?q=L-21"
    curl -H "Authorization: Bearer TOKEN" http://127.0.0.1:8087/api/v1/shipments/1/events

`result` is good or rejected. Codes can be sent as the camera reads them, with the group separator as `\u001d`, or with brackets. `orders/1/codes` returns the unused codes with their `element_string` for the printer. A refused request answers 422 with an `error` text.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| GET | `/api/v1/batches` | Viewer |
| GET | `/api/v1/orders/{id}/codes` | Line operator |
| POST | `/api/v1/batches/{id}/scans` | Line operator |
| POST | `/api/v1/cases` | Line operator |
| POST | `/api/v1/verify` | Viewer |
| GET | `/api/v1/shipments/{id}/events` | Viewer |
<!-- /endpoints -->

## Files

- **Serial numbers received:** one number per line, no heading.
- **Results of the line:** one whole code per line.
- **Code list for the printer:** CSV with `gtin`, `serial`, `expiry_yymmdd`, `lot`, `national_ai`, `national_number` and `readable`. Open it as text: a spreadsheet can damage long numbers.
- **Event files:** EPCIS 2.0 structure in JSON with GS1 Digital Link addresses.

## Limits

- Nothing is reported to a national or European system. The event files were not validated against the official schema or tried with a partner system.
- No printer, camera, scale or reject station is controlled. A line computer must use the files or the API.
- Case and pallet labels carry a Data Matrix. The GS1-128 bar code that many partners ask for is not made.
- The Data Matrix is square and holds up to 174 data words. Print quality must be graded with a verifier on the real pack.
- A check compares a code with the records of this site only. A copied code of a real pack looks genuine until the second one is scanned.
- Packs come back one by one. A whole case cannot be returned with one scan.
- At most 20,000 codes in one order and 100,000 in one batch. All records are held in memory, so it suits a small site and not a large plant with many fast lines.
- No electronic signature with a second password. Release and approval are recorded with the user who is signed in.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
