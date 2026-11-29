package driver

// APIVersion 是 Driver 提供給 MudLib 的相容性版本。
// 世界以 manifest 的 requires.driver_api 宣告所需的最低版本。
// 只有在新增 MudLib 會依賴的功能、或做出不相容變更時才遞增。
const APIVersion = 1
