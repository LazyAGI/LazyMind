import { useEffect, useState } from 'react';
import { numericAppVersion } from './appVersion';
import { getDesktopAppVersion } from './desktopBridge';

// Standalone frontend builds do not include the desktop package.
const [packageVersion] = Object.values(
  import.meta.glob<string>('../../../desktop/electron/package.json', { eager: true, import: 'version' }),
);

export function useAppVersion(): string | undefined {
  const [version, setVersion] = useState<string>();

  useEffect(() => {
    let active = true;
    void getDesktopAppVersion().then((installed) => {
      if (active) {
        setVersion(
          numericAppVersion(installed) ||
          numericAppVersion(import.meta.env.VITE_APP_VERSION) ||
          numericAppVersion(packageVersion) ||
          '0.5.1',
        );
      }
    });
    return () => { active = false; };
  }, []);

  return version;
}
