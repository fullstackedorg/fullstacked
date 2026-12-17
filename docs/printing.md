# Print a PDF

A page that makes a PDF (shipping labels with [pdf-lib](https://pdf-lib.js.org), an invoice, a packing slip) prints it with `printPdf`. The app opens the system print dialog for that PDF: every page in order, each at its own size, with no scaling.

```ts
const bytes = await pdfDoc.save(); // a Uint8Array

if (typeof printPdf === "function") {
    await printPdf(bytes, { title: "Labels" });
} else {
    // a browser: print it from a frame
    const frame = document.createElement("iframe");
    frame.style.display = "none";
    frame.src = URL.createObjectURL(new Blob([bytes], { type: "application/pdf" }));
    frame.onload = () => frame.contentWindow?.print();
    document.body.append(frame);
}
```

## printPdf(data, options)

- `data`: the PDF, as a `Uint8Array`, an `ArrayBuffer`, any other `ArrayBufferView`, or a `Blob`. Anything that doesn't start with `%PDF-` throws a `TypeError`.
- `options.title`: the print job's name, the one the printer queue shows. Without it, the job takes the page's title, else "FullStacked".

It resolves once the PDF is handed to the print dialog, not once it prints: whether the user prints or cancels, the page gets no answer.

One print at a time: a call while the print dialog is up does nothing.

The FullStacked apps set `printPdf` on the page's main frame, before the page's scripts run. Browsers, and the CLI's dev server, have none: test `typeof printPdf === "function"` and fall back as above. `window.print()` is unchanged: it prints the page.

## Pages and paper

Each page prints at the size it has in the PDF: a 4×6 label (288×432 pt) prints at 4×6, a Letter page at Letter. Where the platform lets the app choose the paper, it picks the size of the first page; elsewhere the printer's own paper is used and the page prints at 100% on it.

| Platform | Dialog | Paper |
| --- | --- | --- |
| Mac | The macOS print panel | The first page's size |
| iPhone and iPad | The print sheet | The printer's paper closest to the first page's size |
| Android | The system print dialog | The first page's size (Index Card 4×6, Letter, A4… or a custom size) |
| Windows | Edge's print dialog (WebView2) | The printer's paper, pages centred at actual size |
| Linux (Qt) | The Qt print dialog | Each page's own size |
| Linux (GTK) | The GTK print dialog | The PDF goes to the printer as it is |

On Windows, the PDF prints in WebView2's own PDF viewer: the app adds `/PrintScaling /None` and the job's title to the PDF first, at its end, without changing its pages. On Linux with Qt, pages are drawn at the printer's resolution, up to 300 dpi. On Linux with GTK, the printer has to take PDF, as CUPS printers and Print to File do.

Choosing the printer, or printing without the dialog, is not part of `printPdf`.
