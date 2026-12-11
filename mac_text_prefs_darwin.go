//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>

static void qingdbDisableMacAutoTextFeatures(void) {
	@autoreleasepool {
		NSUserDefaults *defaults = [NSUserDefaults standardUserDefaults];
		// 仅写入当前应用域，覆盖 macOS 系统级自动首字母大写与拼写/标点替换，避免影响 SQL 与数据库输入。
		[defaults setBool:NO forKey:@"NSAutomaticCapitalizationEnabled"];
		[defaults setBool:NO forKey:@"NSAutomaticSpellingCorrectionEnabled"];
		[defaults setBool:NO forKey:@"NSAutomaticQuoteSubstitutionEnabled"];
		[defaults setBool:NO forKey:@"NSAutomaticDashSubstitutionEnabled"];
		[defaults setBool:NO forKey:@"WebAutomaticSpellingCorrectionEnabled"];
	}
}
*/
import "C"

func init() {
	C.qingdbDisableMacAutoTextFeatures()
}
