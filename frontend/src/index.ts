import './ds/global';
import './ds/theme';
import './App';

// Needed for push notifications; a missing or failing worker must not break the app.
if ('serviceWorker' in navigator) void navigator.serviceWorker.register('/sw.js').catch(() => undefined);
