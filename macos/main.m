// 局域网接收端 · macOS 外壳（Objective-C 版）
// 作用：一个真正的原生窗口，内嵌接收服务（LanDropServer），窗口里直接显示控制面板。
// 说明：用 clang + AppKit 编译，不依赖 Swift 运行时，启动更稳、体积更小。

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

static NSString *LFLogPath(void) {
    return [NSHomeDirectory() stringByAppendingPathComponent:@"Library/Logs/LanDrop.log"];
}

static void LFLog(NSString *format, ...) {
    va_list ap;
    va_start(ap, format);
    NSString *msg = [[NSString alloc] initWithFormat:format arguments:ap];
    va_end(ap);

    NSDateFormatter *f = [[NSDateFormatter alloc] init];
    f.dateFormat = @"HH:mm:ss";
    NSString *line = [NSString stringWithFormat:@"[%@] %@\n", [f stringFromDate:[NSDate date]], msg];

    NSFileManager *fm = [NSFileManager defaultManager];
    NSString *path = LFLogPath();
    if (![fm fileExistsAtPath:path]) {
        [[NSFileManager defaultManager] createDirectoryAtPath:[path stringByDeletingLastPathComponent]
                                  withIntermediateDirectories:YES
                                                   attributes:nil
                                                        error:NULL];
        [line writeToFile:path atomically:YES encoding:NSUTF8StringEncoding error:NULL];
        return;
    }
    NSFileHandle *h = [NSFileHandle fileHandleForWritingAtPath:path];
    if (h) {
        @try {
            [h seekToEndOfFile];
            [h writeData:[line dataUsingEncoding:NSUTF8StringEncoding]];
            [h closeFile];
        } @catch (NSException *e) {
        }
    }
}

@interface AppDelegate : NSObject <NSApplicationDelegate, WKNavigationDelegate>
@property (nonatomic, strong) NSWindow *window;
@property (nonatomic, strong) WKWebView *webView;
@property (nonatomic, strong) NSTask *serverTask;
@property (nonatomic, strong) NSMutableString *outBuffer;
@property (nonatomic, assign) BOOL didLoad;
@property (nonatomic, assign) BOOL terminating;
@end

@implementation AppDelegate

- (void)applicationDidFinishLaunching:(NSNotification *)note {
    LFLog(@"应用启动");
    self.outBuffer = [NSMutableString string];
    [self buildMenu];
    [self buildWindow];
    [self startServer];

    __weak AppDelegate *weakSelf = self;
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(8 * NSEC_PER_SEC)), dispatch_get_main_queue(), ^{
        AppDelegate *s = weakSelf;
        if (!s || s.didLoad) return;
        LFLog(@"8 秒内没拿到服务地址，显示错误页");
        [s showError:@"接收服务没能启动。\n\n请检查是否已有另一个实例在运行，或查看日志：\n~/Library/Logs/LanDrop.log"];
    });
}

- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)sender {
    return YES;
}

- (void)applicationWillTerminate:(NSNotification *)note {
    self.terminating = YES;
    if (self.serverTask && self.serverTask.isRunning) {
        [self.serverTask terminate];
    }
    LFLog(@"应用退出");
}

#pragma mark - 界面

- (void)buildMenu {
    NSMenu *mainMenu = [[NSMenu alloc] init];

    NSMenuItem *appItem = [[NSMenuItem alloc] init];
    [mainMenu addItem:appItem];
    NSMenu *appMenu = [[NSMenu alloc] init];
    [appMenu addItemWithTitle:@"关于 局域网接收端"
                      action:@selector(orderFrontStandardAboutPanel:)
               keyEquivalent:@""];
    [appMenu addItem:[NSMenuItem separatorItem]];
    [appMenu addItemWithTitle:@"隐藏" action:@selector(hide:) keyEquivalent:@"h"];
    [appMenu addItemWithTitle:@"退出" action:@selector(terminate:) keyEquivalent:@"q"];
    appItem.submenu = appMenu;

    NSMenuItem *editItem = [[NSMenuItem alloc] init];
    [mainMenu addItem:editItem];
    NSMenu *editMenu = [[NSMenu alloc] initWithTitle:@"编辑"];
    [editMenu addItemWithTitle:@"复制" action:@selector(copy:) keyEquivalent:@"c"];
    [editMenu addItemWithTitle:@"全选" action:@selector(selectAll:) keyEquivalent:@"a"];
    editItem.submenu = editMenu;

    NSApp.mainMenu = mainMenu;
}

- (void)buildWindow {
    NSRect rect = NSMakeRect(0, 0, 900, 840);
    self.window = [[NSWindow alloc] initWithContentRect:rect
                                             styleMask:(NSWindowStyleMaskTitled |
                                                        NSWindowStyleMaskClosable |
                                                        NSWindowStyleMaskMiniaturizable |
                                                        NSWindowStyleMaskResizable)
                                               backing:NSBackingStoreBuffered
                                                 defer:NO];
    self.window.title = @"局域网接收端";
    self.window.minSize = NSMakeSize(660, 560);
    [self.window setFrameAutosaveName:@"LanDropWindow"];
    [self.window center];
    self.window.backgroundColor = [NSColor colorWithCalibratedRed:0.953 green:0.961 blue:0.973 alpha:1.0];

    WKWebViewConfiguration *config = [[WKWebViewConfiguration alloc] init];
    self.webView = [[WKWebView alloc] initWithFrame:rect configuration:config];
    self.webView.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
    self.webView.navigationDelegate = self;
    [self.webView setValue:@NO forKey:@"drawsBackground"];

    self.window.contentView = self.webView;
    [self.window makeKeyAndOrderFront:nil];
    [NSApp activateIgnoringOtherApps:YES];
}

- (void)showError:(NSString *)text {
    NSString *html = [NSString stringWithFormat:
        @"<html><head><meta charset=\"utf-8\"><style>"
         "body{font-family:-apple-system,'PingFang SC',sans-serif;background:#f3f5f8;color:#111827;"
         "display:flex;align-items:center;justify-content:center;height:100vh;margin:0;text-align:center}"
         ".box{max-width:420px}h1{font-size:17px;font-weight:600;margin-bottom:14px}"
         "p{font-size:13px;line-height:1.9;color:#6b7280;white-space:pre-line}</style></head>"
         "<body><div class=\"box\"><h1>启动失败</h1><p>%@</p></div></body></html>", text];
    [self.webView loadHTMLString:html baseURL:nil];
}

#pragma mark - 页面加载反馈（仅自检用）

- (void)webView:(WKWebView *)webView didFinishNavigation:(WKNavigation *)navigation {
    [webView evaluateJavaScript:@"((document.body&&document.body.innerText)||'').replace(/\\s+/g,' ').slice(0,80)"
              completionHandler:^(id result, NSError *error) {
        LFLog(@"窗口内页面已渲染：%@", result ?: @"");
    }];
}

- (void)webView:(WKWebView *)webView didFailNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    LFLog(@"页面加载失败：%@", error.localizedDescription);
}

- (void)webView:(WKWebView *)webView didFailProvisionalNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    LFLog(@"页面连接失败：%@", error.localizedDescription);
}

#pragma mark - 接收服务

- (void)startServer {
    NSString *exeDir = [[[NSBundle mainBundle] executablePath] stringByDeletingLastPathComponent];
    NSString *server = [exeDir stringByAppendingPathComponent:@"LanDropServer"];

    if (![[NSFileManager defaultManager] isExecutableFileAtPath:server]) {
        LFLog(@"找不到 LanDropServer：%@", server);
        [self showError:@"安装包不完整：缺少 LanDropServer。请重新从 dmg 安装。"];
        return;
    }
    LFLog(@"接收服务路径 %@", server);

    NSTask *task = [[NSTask alloc] init];
    task.executableURL = [NSURL fileURLWithPath:server];
    task.arguments = @[@"-no-open"];

    NSPipe *pipe = [NSPipe pipe];
    task.standardOutput = pipe;
    task.standardError = pipe;

    __weak AppDelegate *weakSelf = self;
    pipe.fileHandleForReading.readabilityHandler = ^(NSFileHandle *handle) {
        NSData *data = [handle availableData];
        if (data.length == 0) return;
        NSString *text = [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding];
        if (!text) return;
        dispatch_async(dispatch_get_main_queue(), ^{
            [weakSelf consumeOutput:text];
        });
    };

    task.terminationHandler = ^(NSTask *t) {
        dispatch_async(dispatch_get_main_queue(), ^{
            AppDelegate *s = weakSelf;
            if (!s || s.terminating) return;
            LFLog(@"接收服务已退出，应用随之关闭");
            [NSApp terminate:nil];
        });
    };

    NSError *err = nil;
    if (![task launchAndReturnError:&err]) {
        LFLog(@"接收服务启动失败：%@", err.localizedDescription);
        [self showError:[NSString stringWithFormat:@"接收服务启动失败：\n%@", err.localizedDescription]];
        return;
    }
    self.serverTask = task;
    LFLog(@"接收服务已启动 pid=%d", task.processIdentifier);
}

- (void)consumeOutput:(NSString *)text {
    [self.outBuffer appendString:text];

    if (self.didLoad) return;

    NSRegularExpression *re = [NSRegularExpression regularExpressionWithPattern:@"http://127\\.0\\.0\\.1:[0-9]+/panel"
                                                                      options:0
                                                                        error:NULL];
    NSTextCheckingResult *m = [re firstMatchInString:self.outBuffer
                                             options:0
                                               range:NSMakeRange(0, self.outBuffer.length)];
    if (!m) return;

    NSString *url = [self.outBuffer substringWithRange:m.range];
    self.didLoad = YES;
    LFLog(@"加载面板 %@", url);
    [self.webView loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:url]]];
}

@end

static AppDelegate *gDelegate = nil;

int main(int argc, const char *argv[]) {
    @autoreleasepool {
        NSApplication *app = [NSApplication sharedApplication];
        gDelegate = [[AppDelegate alloc] init];
        app.delegate = gDelegate;
        [app setActivationPolicy:NSApplicationActivationPolicyRegular];
        [app run];
    }
    return 0;
}
