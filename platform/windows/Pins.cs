using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.Json;
using System.Text.RegularExpressions;
using System.Threading.Tasks;

namespace FullStacked
{
    // A pinned project, as the core wrote it in
    // <projects>\.git\fullstacked\pins\<key>\ (core/internal/pins)
    internal class PinData
    {
        public string Key;
        public string Project;
        public string Link;
        public string Name;
        public long Updated;
        public string Dir;

        public string Ico => Path.Combine(this.Dir, "icon.ico");
        public string Png(int size) => Path.Combine(this.Dir, $"icon-{size}.png");
    }

    // The pins' launchers on Windows. The app is MSIX-packaged: what it writes
    // in AppData (the Start menu's folder included) is redirected to the
    // package's own folder, where Start never looks. So a pin is:
    // - a .url shortcut on the desktop, with the pin's icon, which opens the
    //   pin's link through the fullstacked:// protocol (users can edit the
    //   link in its Properties);
    // - an entry of the "Pinned projects" jump list, on a right click of
    //   FullStacked in Start or the taskbar;
    // - the project's window, started from its pin, with an identity of its
    //   own on the taskbar (AppUserModelID, the pin's name and icon): pinned to
    //   the taskbar, it opens the pin's link.
    internal static class Pins
    {
        private static readonly Regex keyPattern = new("^[a-z0-9-]+$");

        public static string PinsDir => Path.Combine(App.projectsRoot, ".git", "fullstacked", "pins");

        // the shortcuts the host wrote, by pin key: unpin and re-pin under
        // another name remove the previous one
        private static string ShortcutsFile => Path.Combine(App.projectsRoot, ".git", "fullstacked", "windows-shortcuts.json");

        // the pin of key, read from the pins folder: a page names a pin, never
        // hands its link or icons to the host
        public static PinData Read(string key)
        {
            if (key == null || !keyPattern.IsMatch(key)) return null;
            string dir = Path.Combine(PinsDir, key);
            try
            {
                using JsonDocument json = JsonDocument.Parse(File.ReadAllText(Path.Combine(dir, "pin.json")));
                JsonElement root = json.RootElement;
                PinData pin = new()
                {
                    Key = root.GetProperty("key").GetString(),
                    Project = root.GetProperty("project").GetString(),
                    Link = root.GetProperty("link").GetString(),
                    Name = root.GetProperty("name").GetString(),
                    Updated = root.TryGetProperty("updated", out JsonElement updated) ? updated.GetInt64() : 0,
                    Dir = dir
                };
                return pin.Key == key ? pin : null;
            }
            catch
            {
                return null;
            }
        }

        public static List<PinData> All()
        {
            if (!Directory.Exists(PinsDir)) return [];
            return Directory.GetDirectories(PinsDir)
                .Select(Path.GetFileName)
                .Where(name => !name.StartsWith("."))
                .Select(Read)
                .Where(pin => pin != null)
                .ToList();
        }

        // the key of the pin in a /pin or /unpin request's data (the Pin JSON)
        public static string KeyOf(string data)
        {
            try
            {
                using JsonDocument json = JsonDocument.Parse(data ?? "");
                return json.RootElement.GetProperty("key").GetString();
            }
            catch
            {
                return null;
            }
        }

        // GET /pin: the pin's desktop shortcut and jump list entry
        public static async Task<(int, string)> Pin(string key)
        {
            PinData pin = Read(key);
            if (pin == null) return (400, $"no pin {key}");

            string shortcut;
            try
            {
                RemoveShortcut(key);
                shortcut = WriteShortcut(pin);
            }
            catch (Exception e)
            {
                return (500, $"could not write the shortcut: {e.Message}");
            }
            await UpdateJumpList();
            return (200, $"Its shortcut is on the desktop: {shortcut}. Right-click FullStacked in Start or the taskbar for your pinned projects.");
        }

        // GET /unpin: the shortcut and the jump list entry go
        public static async Task<(int, string)> Unpin(string key)
        {
            if (key == null || !keyPattern.IsMatch(key)) return (400, $"no pin {key}");
            RemoveShortcut(key);
            await UpdateJumpList();
            return (200, "");
        }

        private static string Desktop => Environment.GetFolderPath(Environment.SpecialFolder.DesktopDirectory);

        private static string WriteShortcut(PinData pin)
        {
            string file = Path.Combine(Desktop, FileName(pin.Name) + ".url");
            // the pin's own shortcut is gone (RemoveShortcut): a file there is
            // the user's, or another pin's of the same name
            for (int i = 2; File.Exists(file); i++)
            {
                file = Path.Combine(Desktop, $"{FileName(pin.Name)} ({i}).url");
            }
            // Explorer reads the icon from outside the package: the real path
            string content = string.Join("\r\n", [
                "[InternetShortcut]",
                "URL=" + pin.Link,
                "IconFile=" + RealPath(pin.Ico),
                "IconIndex=0",
                ""
            ]);
            File.WriteAllText(file, content, new UTF8Encoding(false));

            Dictionary<string, string> shortcuts = ReadShortcuts();
            shortcuts[pin.Key] = file;
            WriteShortcuts(shortcuts);
            return file;
        }

        private static void RemoveShortcut(string key)
        {
            Dictionary<string, string> shortcuts = ReadShortcuts();
            if (!shortcuts.TryGetValue(key, out string file)) return;
            try
            {
                if (File.Exists(file)) File.Delete(file);
            }
            catch { }
            shortcuts.Remove(key);
            WriteShortcuts(shortcuts);
        }

        private static Dictionary<string, string> ReadShortcuts()
        {
            try
            {
                return JsonSerializer.Deserialize<Dictionary<string, string>>(File.ReadAllText(ShortcutsFile)) ?? [];
            }
            catch
            {
                return [];
            }
        }

        private static void WriteShortcuts(Dictionary<string, string> shortcuts)
        {
            Directory.CreateDirectory(Path.GetDirectoryName(ShortcutsFile));
            File.WriteAllText(ShortcutsFile, JsonSerializer.Serialize(shortcuts));
        }

        private static string FileName(string name)
        {
            StringBuilder safe = new();
            foreach (char c in name)
            {
                safe.Append(Path.GetInvalidFileNameChars().Contains(c) ? '-' : c);
            }
            string result = safe.ToString().Trim().TrimEnd('.');
            return result.Length > 0 ? result : "FullStacked project";
        }

        // A path the app sees under %LOCALAPPDATA% is in the package's
        // LocalCache for everyone else (Explorer, the taskbar)
        public static string RealPath(string path)
        {
            try
            {
                string local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
                string relative = Path.GetRelativePath(local, path);
                if (relative.StartsWith("..") || Path.IsPathRooted(relative)) return path;
                string cache = Windows.Storage.ApplicationData.Current.LocalCacheFolder.Path;
                string redirected = Path.Combine(cache, "Local", relative);
                return File.Exists(redirected) || Directory.Exists(redirected) ? redirected : path;
            }
            catch
            {
                return path;
            }
        }

        // The "Pinned projects" group of the app's jump list, latest first.
        // An entry launches the app with the pin's link as its argument
        // (App.OnLaunched). Its logo is a copy of the pin's icon in the app's
        // LocalState (ms-appdata:///local/).
        public static async Task UpdateJumpList()
        {
            try
            {
                if (!Windows.UI.StartScreen.JumpList.IsSupported()) return;
                List<PinData> pins = All().OrderByDescending(pin => pin.Updated).ToList();

                string logos = Path.Combine(Windows.Storage.ApplicationData.Current.LocalFolder.Path, "pins");
                if (Directory.Exists(logos)) Directory.Delete(logos, true);
                Directory.CreateDirectory(logos);

                var list = await Windows.UI.StartScreen.JumpList.LoadCurrentAsync();
                list.SystemGroupKind = Windows.UI.StartScreen.JumpListSystemGroupKind.None;
                list.Items.Clear();
                foreach (PinData pin in pins)
                {
                    var item = Windows.UI.StartScreen.JumpListItem.CreateWithArguments(pin.Link, pin.Name);
                    item.GroupName = "Pinned projects";
                    item.Description = pin.Link;
                    try
                    {
                        File.Copy(pin.Png(48), Path.Combine(logos, pin.Key + ".png"), true);
                        item.Logo = new Uri($"ms-appdata:///local/pins/{pin.Key}.png");
                    }
                    catch { }
                    list.Items.Add(item);
                }
                await list.SaveAsync();
            }
            catch (Exception e)
            {
                System.Diagnostics.Debug.WriteLine($"jump list: {e}");
            }
        }

        // The window of a project started from its pin: its own taskbar
        // button, with the pin's name and icon, which relaunches the pin's link
        // once pinned to the taskbar
        public static void SetWindowIdentity(IntPtr hwnd, PinData pin)
        {
            try
            {
                Guid iid = typeof(IPropertyStore).GUID;
                if (SHGetPropertyStoreForWindow(hwnd, ref iid, out IPropertyStore store) != 0 || store == null) return;
                try
                {
                    SetString(store, PKEY_RelaunchCommand, $"explorer.exe \"{pin.Link}\"");
                    SetString(store, PKEY_RelaunchDisplayNameResource, pin.Name);
                    SetString(store, PKEY_RelaunchIconResource, RealPath(pin.Ico) + ",0");
                    // set last: the taskbar reads the relaunch properties with it
                    SetString(store, PKEY_AppUserModel_ID, "FullStacked.Pin." + pin.Key);
                    store.Commit();
                }
                finally
                {
                    Marshal.ReleaseComObject(store);
                }
            }
            catch (Exception e)
            {
                System.Diagnostics.Debug.WriteLine($"window identity: {e}");
            }
        }

        private static readonly Guid AppUserModelFmtid = new("9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3");
        private static PROPERTYKEY PKEY_RelaunchCommand => new() { fmtid = AppUserModelFmtid, pid = 2 };
        private static PROPERTYKEY PKEY_RelaunchIconResource => new() { fmtid = AppUserModelFmtid, pid = 3 };
        private static PROPERTYKEY PKEY_RelaunchDisplayNameResource => new() { fmtid = AppUserModelFmtid, pid = 4 };
        private static PROPERTYKEY PKEY_AppUserModel_ID => new() { fmtid = AppUserModelFmtid, pid = 5 };

        private static void SetString(IPropertyStore store, PROPERTYKEY key, string value)
        {
            PROPVARIANT variant = new() { vt = 31 /* VT_LPWSTR */, pointer = Marshal.StringToCoTaskMemUni(value) };
            try
            {
                store.SetValue(ref key, ref variant);
            }
            finally
            {
                Marshal.FreeCoTaskMem(variant.pointer);
            }
        }

        [StructLayout(LayoutKind.Sequential, Pack = 4)]
        private struct PROPERTYKEY
        {
            public Guid fmtid;
            public uint pid;
        }

        // 24 bytes on 64-bit Windows: the type, three reserved words, then the
        // value (a string pointer here)
        [StructLayout(LayoutKind.Explicit, Size = 24)]
        private struct PROPVARIANT
        {
            [FieldOffset(0)] public ushort vt;
            [FieldOffset(8)] public IntPtr pointer;
        }

        [ComImport, Guid("886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
        private interface IPropertyStore
        {
            [PreserveSig] int GetCount(out uint count);
            [PreserveSig] int GetAt(uint index, out PROPERTYKEY key);
            [PreserveSig] int GetValue(ref PROPERTYKEY key, out PROPVARIANT value);
            [PreserveSig] int SetValue(ref PROPERTYKEY key, ref PROPVARIANT value);
            [PreserveSig] int Commit();
        }

        [DllImport("shell32.dll")]
        private static extern int SHGetPropertyStoreForWindow(IntPtr hwnd, ref Guid iid, out IPropertyStore store);
    }
}
