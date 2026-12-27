package previewenv

import "golang.org/x/sys/windows"

func platformEnv(dir string) ([]string, error) {
	win, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	return []string{
		"SystemRoot=" + win, "WINDIR=" + win, "PATH=" + system + ";" + win,
		"USERPROFILE=" + dir, "APPDATA=" + dir, "LOCALAPPDATA=" + dir,
	}, nil
}
