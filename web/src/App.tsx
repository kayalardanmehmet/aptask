import { useAppStore } from './store/AppStore';
import { AppShell } from './components/AppShell';
import { LoginView } from './components/LoginView';
import { ToastContainer } from './components/ui/ToastContainer';
import { BrandMark } from './components/ui/Badges';

export default function App() {
  const { user, authLoading } = useAppStore();

  if (authLoading) {
    return (
      <div
        className="min-h-screen flex items-center justify-center"
        style={{ backgroundColor: 'var(--bg-canvas)' }}
      >
        <div className="flex items-center gap-3 opacity-75">
          <BrandMark size={28} />
          <div className="h-4 w-24 rounded-md skeleton" />
        </div>
      </div>
    );
  }

  return (
    <>
      {user ? <AppShell /> : <LoginView />}
      <ToastContainer />
    </>
  );
}
