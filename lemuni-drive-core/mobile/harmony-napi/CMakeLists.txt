# 在 HarmonyOS 工程里由 DevEco / hvigor 编译 NAPI 适配层时使用（entry/build-profile.json5 的 externalNativeOptions 指向本文件）。
# 需要先运行 scripts/build-mobile-harmony.sh 生成 libLemuniDriveCore.so，并用 LMD_CORE_DIR 指向它所在目录
# （默认 ${CMAKE_CURRENT_SOURCE_DIR}/../../../dist/mobile/harmony/${OHOS_ARCH}）。
# scripts/build-mobile-harmony.sh 也会直接用 NDK 的 clang 编译出 liblemunidrive_napi.so，不用 CMake 也可以。
cmake_minimum_required(VERSION 3.5.0)
project(lemunidrive_napi C)

if(NOT DEFINED LMD_CORE_DIR)
  set(LMD_CORE_DIR "${CMAKE_CURRENT_SOURCE_DIR}/../../../dist/mobile/harmony/${OHOS_ARCH}")
endif()

add_library(LemuniDriveCore SHARED IMPORTED)
set_target_properties(LemuniDriveCore PROPERTIES IMPORTED_LOCATION "${LMD_CORE_DIR}/libLemuniDriveCore.so")

add_library(lemunidrive_napi SHARED src/lemunidrive_napi.c)
target_include_directories(lemunidrive_napi PRIVATE include)
target_compile_options(lemunidrive_napi PRIVATE -Wall -Wextra -O2)
target_link_libraries(lemunidrive_napi PUBLIC LemuniDriveCore libace_napi.z.so)
