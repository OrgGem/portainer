// Keep noVNC in a separate webpack chunk. The project's TypeScript module
// target is ES2015, which predates the dynamic import expression.
export function loadViewer() {
  return import('@novnc/novnc');
}
