import { Window } from 'happy-dom';

const dom = new Window({ url: 'http://localhost/' });

Object.assign(globalThis, {
    window: dom,
    document: dom.document,
    Document: dom.Document,
    customElements: dom.customElements,
    HTMLElement: dom.HTMLElement,
    Element: dom.Element,
    Node: dom.Node,
    Event: dom.Event,
    EventTarget: dom.EventTarget,
    IntersectionObserver: dom.IntersectionObserver,
    CustomEvent: dom.CustomEvent,
    ShadowRoot: dom.ShadowRoot,
    CSSStyleSheet: dom.CSSStyleSheet,
    MutationObserver: dom.MutationObserver,
    ResizeObserver: dom.ResizeObserver,
    getComputedStyle: dom.getComputedStyle.bind(dom),
    requestAnimationFrame: dom.requestAnimationFrame.bind(dom),
    cancelAnimationFrame: dom.cancelAnimationFrame.bind(dom),
    navigator: dom.navigator
});

if (!Element.prototype.getAnimations) {
    Element.prototype.getAnimations = () => [];
}
if (!Element.prototype.animate) {
    Element.prototype.animate = () => {
        const animation = new dom.EventTarget();
        queueMicrotask(() => animation.dispatchEvent(new dom.Event('finish')));
        return animation as unknown as Animation;
    };
}
