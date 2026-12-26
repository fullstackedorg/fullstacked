/** What tells its listeners about `Events`: each name with its arguments. */
export class Emitter<Events extends Record<string, any[]>> {
    private listeners = new Map<keyof Events, Set<(...args: any[]) => void>>();

    on<E extends keyof Events>(
        event: E,
        listener: (...args: Events[E]) => void
    ): this {
        let listeners = this.listeners.get(event);
        if (!listeners) this.listeners.set(event, (listeners = new Set()));
        listeners.add(listener);
        return this;
    }

    off<E extends keyof Events>(
        event: E,
        listener: (...args: Events[E]) => void
    ): this {
        this.listeners.get(event)?.delete(listener);
        return this;
    }

    protected emit<E extends keyof Events>(event: E, ...args: Events[E]) {
        this.listeners.get(event)?.forEach((listener) => listener(...args));
    }
}
