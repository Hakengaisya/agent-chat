using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.IO.Compression;
using System.Net;
using System.Net.Sockets;
using System.Reflection;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows.Forms;

[assembly: AssemblyTitle("AgentChat Setup")]
[assembly: AssemblyProduct("AgentChat")]
[assembly: AssemblyVersion("0.2.0.0")]

internal sealed class Setup : Form
{
    static readonly string[] Clients = { "agy", "claude", "codex", "omp", "cursor" };
    static readonly string[] Names = { "Antigravity", "Claude Code", "Codex", "OMP", "Cursor" };
    static readonly string BaseDir = ResolveInstallRoot();
    static readonly string Launcher = Path.Combine(BaseDir, "agent-chat.exe");
    static readonly string DataDbHint = @"%LOCALAPPDATA%\AgentChat\agent-chat.db";
    static readonly Color Canvas = Color.FromArgb(13, 16, 21);
    static readonly Color Surface = Color.FromArgb(22, 27, 36);
    static readonly Color Accent = Color.FromArgb(56, 189, 248);
    static readonly Color Secondary = Color.FromArgb(163, 177, 198);
    readonly CheckBox[] select = new CheckBox[Clients.Length];
    readonly Label[] notes = new Label[Clients.Length];
    readonly Button submit;
    readonly Button cancel;
    readonly Label status;
    readonly Label heading;
    readonly Label intro;
    readonly Label modeHeader;
    bool running, done;
    string installedBuild;

    enum HubState { Stopped, Current, Previous, Unavailable }

    static string ResolveInstallRoot()
    {
        string localAppData = Environment.GetEnvironmentVariable("LOCALAPPDATA");
        if (String.IsNullOrWhiteSpace(localAppData))
            localAppData = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
        return Path.Combine(localAppData, "Programs", "AgentChat");
    }

    static HubState Identify(string json, string selected)
    {
        var data = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(json);
        object service, health, id;
        if (data == null || !data.TryGetValue("service", out service) ||
            (service as string) != "agent-chat" || !data.TryGetValue("status", out health) ||
            (health as string) != "ok") return HubState.Unavailable;
        if (String.IsNullOrEmpty(selected) || selected.Length != 64) return HubState.Unavailable;
        return data.TryGetValue("build_id", out id) && selected == id as string ? HubState.Current : HubState.Previous;
    }

    static HubState InspectHub(string selected)
    {
        try
        {
            var req = (HttpWebRequest)WebRequest.Create("http://127.0.0.1:47291/healthz");
            req.Proxy = null;
            req.Timeout = req.ReadWriteTimeout = 1400;
            req.AllowAutoRedirect = false;
            req.KeepAlive = false;
            using (var response = (HttpWebResponse)req.GetResponse())
            using (var reader = new StreamReader(response.GetResponseStream()))
            {
                char[] body = new char[8192];
                int n = reader.ReadBlock(body, 0, body.Length);
                if (response.StatusCode != HttpStatusCode.OK || n == body.Length) return HubState.Unavailable;
                return Identify(new string(body, 0, n), selected);
            }
        }
        catch (WebException ex)
        {
            var socket = ex.GetBaseException() as SocketException;
            if (socket != null && socket.SocketErrorCode == SocketError.ConnectionRefused) return HubState.Stopped;
            return HubState.Unavailable;
        }
        catch (Exception) { return HubState.Unavailable; }
    }

    void ShowHubState(HubState state)
    {
        bool blocked = state == HubState.Previous || state == HubState.Unavailable;
        string shortId = !String.IsNullOrEmpty(installedBuild) && installedBuild.Length >= 10
            ? installedBuild.Substring(0, 10) : "unknown";
        if (state == HubState.Previous)
        {
            heading.Text = "Restart the running Hub";
            intro.Text = "Another AgentChat build is serving on port 47291. Close that Hub and check again. Existing data at " + DataDbHint + " is preserved.";
        }
        else if (state == HubState.Unavailable)
        {
            heading.Text = "Check the local Hub";
            intro.Text = "Setup could not verify port 47291. Make sure no other service occupies it, then check again. Existing data at " + DataDbHint + " is preserved.";
        }
        else if (state == HubState.Stopped)
        {
            heading.Text = "AgentChat is installed";
            intro.Text = "Launch AgentChat to start the local Hub on port 47291 and open the web interface. Existing data at " + DataDbHint + " is preserved.";
        }
        else
        {
            heading.Text = "AgentChat is ready";
            intro.Text = "The installed build is already serving on port 47291. Open AgentChat in your browser. Existing data at " + DataDbHint + " is preserved.";
        }
        status.Text = "Installed build " + shortId + (state == HubState.Current ? " \u00B7 Running" : state == HubState.Stopped ? " \u00B7 Ready to start" : " \u00B7 Not active");
        submit.Text = blocked ? "Check again" : "Open AgentChat";
        cancel.Text = "Close";
    }

    async void CheckAndOpen()
    {
        if (running) return;
        running = true;
        submit.Enabled = cancel.Enabled = false;
        try
        {
            HubState state = await Task.Run(() => InspectHub(installedBuild));
            ShowHubState(state);
            if (state == HubState.Previous || state == HubState.Unavailable) return;
            Process.Start(new ProcessStartInfo(Launcher, "serve --addr 127.0.0.1:47291 --open") {
                UseShellExecute = false, CreateNoWindow = true, WorkingDirectory = BaseDir
            });
            running = false;
            Close();
        }
        catch (Exception err) { MessageBox.Show(this, err.Message, Text, MessageBoxButtons.OK, MessageBoxIcon.Error); }
        finally
        {
            running = false;
            if (!IsDisposed) submit.Enabled = cancel.Enabled = true;
        }
    }

    static void Unpack(string folder)
    {
        Directory.CreateDirectory(folder);
        string[] files = { "agent-chat.exe", "LICENSE", "NOTICE" };
        for (int i = 0; i < files.Length; ++i)
        {
            using (var resource = Assembly.GetExecutingAssembly().GetManifestResourceStream("bundle" + i))
            {
                if (resource == null) throw new InvalidDataException("Missing embedded resource bundle" + i + ".");
                using (var compressed = new GZipStream(resource, CompressionMode.Decompress))
                using (var target = File.Open(Path.Combine(folder, files[i]), FileMode.CreateNew, FileAccess.Write))
                    compressed.CopyTo(target);
            }
        }
    }

    static string Run(string program, string args)
    {
        var info = new ProcessStartInfo(program, args) {
            UseShellExecute = false, CreateNoWindow = true, RedirectStandardError = true,
            RedirectStandardOutput = true, WorkingDirectory = Path.GetDirectoryName(program)
        };
        using (var proc = Process.Start(info))
        {
            var outputTask = proc.StandardOutput.ReadToEndAsync();
            var errorTask = proc.StandardError.ReadToEndAsync();
            proc.WaitForExit();
            string stdout = outputTask.Result;
            string stderr = errorTask.Result;
            if (proc.ExitCode != 0)
            {
                string detail = !String.IsNullOrWhiteSpace(stderr) ? stderr.Trim() : stdout.Trim();
                if (String.IsNullOrEmpty(detail)) detail = Path.GetFileName(program) + " exited with code " + proc.ExitCode + ".";
                throw new InvalidOperationException(detail);
            }
            return stdout;
        }
    }

    static void Install(string choices)
    {
        string stage = Path.Combine(BaseDir, ".setup-" + Guid.NewGuid().ToString("N"));
        try
        {
            Unpack(stage);
            Run(Path.Combine(stage, "agent-chat.exe"), "install --clients " + choices);
        }
        finally
        {
            if (Directory.Exists(stage)) Directory.Delete(stage, true);
        }
    }

    Label TextAt(string caption, int left, int top, int width, int height, float size, bool bold, Color color)
    {
        var label = new Label {
            Text = caption, Bounds = new Rectangle(left, top, width, height),
            ForeColor = color, Font = new Font("Segoe UI", size, bold ? FontStyle.Bold : FontStyle.Regular),
            AutoEllipsis = true, UseMnemonic = false
        };
        Controls.Add(label);
        return label;
    }

    Button ActionButton(string label, int x, int width, bool primary)
    {
        var b = new Button {
            Text = label, Bounds = new Rectangle(x, 552, width, 42),
            BackColor = primary ? Accent : Surface, ForeColor = primary ? Canvas : Color.White,
            Font = new Font("Segoe UI", 10, FontStyle.Bold), FlatStyle = FlatStyle.Flat, Cursor = Cursors.Hand
        };
        b.FlatAppearance.BorderSize = 0;
        Controls.Add(b);
        return b;
    }

    Setup()
    {
        Text = "AgentChat Setup";
        StartPosition = FormStartPosition.CenterScreen;
        FormBorderStyle = FormBorderStyle.FixedSingle;
        MaximizeBox = false;
        AutoScaleDimensions = new SizeF(96, 96);
        AutoScaleMode = AutoScaleMode.Dpi;
        ClientSize = new Size(650, 622);
        BackColor = Canvas;
        ForeColor = Color.White;
        Font = new Font("Segoe UI", 10);
        var assembly = Assembly.GetExecutingAssembly();
        using (var stream = assembly.GetManifestResourceStream("brand.ico"))
        using (var icon = new Icon(stream, 32, 32))
            Icon = (Icon)icon.Clone();
        var logo = new PictureBox {
            Bounds = new Rectangle(32, 26, 44, 44), SizeMode = PictureBoxSizeMode.Zoom
        };
        using (var stream = assembly.GetManifestResourceStream("brand.png"))
        using (var image = Image.FromStream(stream, false, true))
            logo.Image = new Bitmap(image);
        var windowIcon = Icon;
        var headerImage = logo.Image;
        Disposed += delegate { windowIcon.Dispose(); headerImage.Dispose(); };
        Controls.Add(logo);
        TextAt("AgentChat", 86, 30, 355, 40, 19, true, Color.White);
        TextAt("WINDOWS    /    64-BIT", 469, 41, 169, 25, 9, true, Accent);
        bool update = File.Exists(Launcher);
        heading = TextAt(update ? "Update AgentChat" : "Install AgentChat", 34, 91, 575, 47, 21, true, Color.White);
        intro = TextAt("Choose which AI clients to register with local zero-config MCP. Your existing database at " + DataDbHint + " is always preserved.", 37, 143, 573, 50, 10.5f, false, Secondary);
        TextAt("CLIENTS", 37, 208, 190, 24, 9, true, Accent);
        modeHeader = TextAt("MCP REGISTRATION", 246, 208, 362, 24, 9, true, Accent);
        for (int i = 0; i < Clients.Length; ++i)
        {
            var row = new Panel { Bounds = new Rectangle(38, 234 + 42 * i, 574, 40), BackColor = Surface };
            var option = new CheckBox {
                Text = Names[i], Bounds = new Rectangle(15, 4, 210, 31),
                FlatStyle = FlatStyle.Standard, Cursor = Cursors.Hand, ForeColor = Color.White
            };
            var note = new Label {
                Text = "Local zero-config MCP", Bounds = new Rectangle(232, 9, 326, 22),
                ForeColor = Secondary, Font = new Font("Segoe UI", 9.5f, FontStyle.Regular),
                UseMnemonic = false, AutoEllipsis = true
            };
            select[i] = option;
            notes[i] = note;
            row.Controls.Add(option);
            row.Controls.Add(note);
            Controls.Add(row);
        }
        TextAt("INSTALL LOCATION", 37, 464, 200, 23, 9, true, Accent);
        TextAt(BaseDir + Environment.NewLine + "Data preserved: " + DataDbHint, 37, 488, 575, 47, 10, false, Secondary);
        status = TextAt("Select no clients to install only the AgentChat binary.", 37, 552, 298, 54, 9, false, Secondary);
        cancel = ActionButton("Cancel", 346, 96, false);
        submit = ActionButton(update ? "Update" : "Install", 454, 158, true);
        cancel.Click += delegate { Close(); };
        submit.Click += Start;
        CancelButton = cancel;
        FormClosing += delegate(object s, FormClosingEventArgs e) { e.Cancel = running; };
    }

    void Start(object sender, EventArgs e)
    {
        if (done)
        {
            CheckAndOpen();
            return;
        }
        var chosen = new List<string>();
        for (int i = 0; i < Clients.Length; ++i)
        {
            if (select[i].Checked) chosen.Add(Clients[i]);
        }
        running = true;
        foreach (var c in select) c.Parent.Enabled = false;
        submit.Enabled = cancel.Enabled = false;
        status.Text = "Installing AgentChat and checking port 47291...";
        string selection = chosen.Count == 0 ? "none" : String.Join(",", chosen);
        Task.Run(() => {
            Install(selection);
            installedBuild = File.ReadAllText(Path.Combine(BaseDir, "active-version")).Trim();
            if (!Regex.IsMatch(installedBuild, "^[a-f0-9]{64}$"))
                throw new InvalidDataException("Unable to verify the selected build.");
            return InspectHub(installedBuild);
        }).ContinueWith(task =>
            BeginInvoke(new Action(() => Finish(task))));
    }

    void Finish(Task<HubState> task)
    {
        try
        {
            if (task.IsFaulted) throw task.Exception.GetBaseException();
            modeHeader.Text = "CONNECTION STATUS";
            for (int i = 0; i < Clients.Length; ++i)
            {
                var row = select[i].Parent;
                row.Enabled = true;
                select[i].Visible = false;
                notes[i].Visible = false;
                var title = new Label {
                    Text = Names[i], Bounds = new Rectangle(15, 9, 210, 22),
                    ForeColor = Color.White, Font = new Font("Segoe UI", 10, FontStyle.Regular),
                    UseMnemonic = false
                };
                var summary = new Label {
                    Text = select[i].Checked ? "Registered" : "Unchanged",
                    Bounds = new Rectangle(232, 9, 326, 22),
                    ForeColor = select[i].Checked ? Accent : Secondary,
                    Font = new Font("Segoe UI", 10, FontStyle.Regular),
                    UseMnemonic = false
                };
                row.Controls.Add(title);
                row.Controls.Add(summary);
            }
            done = true;
            ShowHubState(task.Result);
        }
        catch (Exception err)
        {
            status.Text = "Setup did not finish. Check the error and retry.";
            MessageBox.Show(this, err.Message, Text, MessageBoxButtons.OK, MessageBoxIcon.Error);
        }
        finally
        {
            running = false;
            foreach (var c in select) c.Parent.Enabled = true;
            submit.Enabled = cancel.Enabled = true;
        }
    }

    static int VerifyBundle()
    {
        string dir = Path.Combine(Path.GetTempPath(), "AgentChat-verify-" + Guid.NewGuid().ToString("N"));
        try
        {
            Unpack(dir);
            foreach (string doc in new[] { "LICENSE", "NOTICE" })
            {
                var info = new FileInfo(Path.Combine(dir, doc));
                if (!info.Exists || info.Length == 0)
                    throw new InvalidDataException(doc + " is missing or empty.");
            }
            var assembly = Assembly.GetExecutingAssembly();
            using (var ico = assembly.GetManifestResourceStream("brand.ico"))
            {
                if (ico == null || ico.Length == 0) throw new InvalidDataException("Missing brand.ico resource.");
            }
            using (var png = assembly.GetManifestResourceStream("brand.png"))
            {
                if (png == null || png.Length == 0) throw new InvalidDataException("Missing brand.png resource.");
            }
            string exe = Path.Combine(dir, "agent-chat.exe");
            Run(exe, "install --dry-run");
            string versionJson = Run(exe, "version --json");
            var meta = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(versionJson);
            object versionVal, buildIdVal;
            if (meta == null ||
                !meta.TryGetValue("version", out versionVal) || String.IsNullOrWhiteSpace(versionVal as string) ||
                !meta.TryGetValue("build_id", out buildIdVal) || !Regex.IsMatch((buildIdVal as string) ?? "", "^[a-f0-9]{64}$"))
                throw new InvalidDataException("version --json output is invalid.");
            string notice = Run(exe, "license --notice");
            if (String.IsNullOrWhiteSpace(notice))
                throw new InvalidDataException("license --notice output is empty.");
            return 0;
        }
        catch (Exception err)
        {
            try { Console.Error.WriteLine(err.Message); } catch { }
            return 1;
        }
        finally
        {
            if (Directory.Exists(dir)) Directory.Delete(dir, true);
        }
    }

    [STAThread]
    static int Main(string[] args)
    {
        if (args.Length == 1 && args[0] == "--verify-bundle") return VerifyBundle();
        if (args.Length != 0) return 2;
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        using (var setup = new Setup()) Application.Run(setup);
        return 0;
    }
}
