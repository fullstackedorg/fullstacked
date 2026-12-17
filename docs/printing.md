# Printing

A page prints in a FullStacked app the way it prints in a browser. There is no FullStacked API to call: the code that prints in Chrome, Safari or Firefox prints in the apps too, and so do the printing libraries that use it ([print-js](https://printjs.crabbly.com), [react-to-print](https://github.com/MatthewHerbst/react-to-print), [pdfmake](https://pdfmake.github.io), [jsPDF](https://github.com/parallax/jsPDF)).

| The page does | It prints |
| --- | --- |
| `window.print()` | The page |
| `frame.contentWindow.print()` on a frame that shows a PDF | The PDF, every page at its own size |
| `frame.contentWindow.print()` on a frame that shows HTML, an image or text | That frame's document alone |
| `print()` in a frame's own script | That frame's document alone |
| Shows a PDF that asks to be printed once it opens, in a frame or a `window.open()` window (pdfmake's `print()`, jsPDF's `autoPrint()`) | The PDF |
| `window.open()`, writes a document into it, then calls `print()` on it | That document |

## Print bytes

Bytes the page made (a `Uint8Array`, an `ArrayBuffer`) print from a frame, as a browser has them: a `Blob` of their type, its object URL in a frame, then `print()` on the frame.

```ts
function printBytes(bytes: Uint8Array | ArrayBuffer, type: string) {
    const frame = document.createElement("iframe");
    frame.style.display = "none";
    frame.src = URL.createObjectURL(new Blob([bytes], { type }));
    frame.onload = () => frame.contentWindow?.print();
    document.body.append(frame);
}

printBytes(await pdfDoc.save(), "application/pdf"); // shipping labels made with pdf-lib
printBytes(png, "image/png");
```

A PDF prints every page in order, each at the size it has in the PDF, with no scaling: a 4×6 label (288×432 pt) prints at 4×6, a Letter page at Letter. Where the platform lets the app choose the paper, it picks the size of the first page; elsewhere the printer's own paper is used and the page prints at 100% on it. The frame's `title` attribute, else the page's title, names the print job.

## A frame's document

A frame's document prints on its own, as in a browser: its styles, `@media print` rules included, its canvases and the values typed in its fields. The apps load it as it is at the moment `print()` is called (after `beforeprint`), without its scripts, at the paper's width. Fonts the frame added with the `FontFace` API, not with CSS, are not part of it.

## The platforms

| Platform | Dialog | A PDF's paper |
| --- | --- | --- |
| Mac | The macOS print panel | The first page's size |
| iPhone and iPad | The print sheet | The printer's paper closest to the first page's size |
| Android | The system print dialog | The first page's size (Index Card 4×6, Letter, A4… or a custom size) |
| Windows | Edge's print dialog (WebView2) | The printer's paper, pages centred at actual size |
| Linux (Qt) | The Qt print dialog | Each page's own size |
| Linux (GTK) | The GTK print dialog | The PDF goes to the printer as it is |

One print at a time: a print while the dialog is up does nothing. The page gets no answer: whether the user prints or cancels, `print()` returns at once, as it does in a browser where the dialog doesn't block.

On Windows, a PDF prints in WebView2's own PDF viewer: the app adds `/PrintScaling /None` and the job's title to the PDF first, at its end, without changing its pages. On Linux with Qt, a PDF's pages are drawn at the printer's resolution, up to 300 dpi. On Linux with GTK, the printer has to take PDF, as CUPS printers and Print to File do.

A frame of another origin (a page from another site) prints as the webview prints it, or not at all: the apps leave it alone.

Choosing the printer, or printing without the dialog, is not part of printing in a page.

## How it works

Each app runs [platform/shared/print.js](../platform/shared/print.js) in every frame of the page, before the page's scripts. It takes the frames' `print()`, reads the PDF or the document they show, and hands it to the app, which prints it natively; the comment at the top of the file describes what each app provides.
