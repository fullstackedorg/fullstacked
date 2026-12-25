type Order = { id: number; lines?: string[] };

export function fail() {
    const order: Order = { id: 4471 };
    console.debug("about to fail");
    throw new Error(`order ${order.id} has no lines`);
}
