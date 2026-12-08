// A page whose fetches get their answers on GET /stream: the test drops that
// connection and checks a fetch still settles.
(globalThis as any).fetchText = async (url: string) => {
    const response = await fetch(url);
    return response.text();
};
document.body.classList.add("ready");
